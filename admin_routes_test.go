package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAPIContact(t *testing.T) {
	for _, raw := range []string{"mailto:a+b@example.org", "https://example.org/contact?lang=en&site=one"} {
		if got := apiContact(raw); got != raw {
			t.Errorf("valid contact changed to %q", got)
		}
	}
	for _, raw := range []string{"", "http://example.org", "https://a:pass@example.org", "https:invalid", "mailto:bad", "mailto:hello@example.org?body=token", "mailto:a@example.org%0ABcc:x", "javascript:alert(1)", "//example.org"} {
		if apiContact(raw) != "" {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestTokenRoutes(t *testing.T) {
	original, home, faq, resolver := AppConfig, langPages, faqPages, defaultResolver
	t.Cleanup(func() { AppConfig, langPages, faqPages, defaultResolver = original, home, faq, resolver })
	defaultResolver = localResolver(t)
	AppConfig = defaultRuntimeConfig()
	AppConfig.AppVersion = "test"
	AppConfig.GAID = "G-TEST-ADMIN"
	cfg := developerConfig("com")
	digest := sha256.Sum256([]byte(testAdminKey))
	cfg.AdminKeySHA256 = hex.EncodeToString(digest[:])
	cfg.Contact = apiContact("https://example.org/contact?lang=en&site=one")
	dir := t.TempDir()
	cfg.DBPath = dir + "/private.sqlite"
	var h http.Handler
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", testAdminOrigin+path, nil))
		return rec
	}
	// Configuration alone must never expose a contact link or management
	// endpoints if the database cannot be opened.
	for _, mode := range []string{"disabled", "missing admin", "bad database"} {
		bad := cfg
		switch mode {
		case "disabled":
			bad.Enabled = false
		case "missing admin":
			bad.AdminKeySHA256 = ""
		case "bad database":
			bad.DBPath = dir
		}
		AppConfig.DeveloperAPI = bad
		if store := configuredTokenStore(bad); store != nil {
			store.Close()
			t.Fatal(mode)
		}
		h = newHandler(nil, previewLimiter(), nil)
		for _, path := range []string{developerAPIPath, "/admin/tokens", "/admin/tokens.js", "/admin/tokens.css", "/admin/api/tokens"} {
			if rec := get(path); rec.Code != 404 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Errorf("%s exposed %s", mode, path)
			}
		}
		if get("/zh/").Code != 200 || strings.Contains(get("/api.html").Body.String(), "example.org/contact") {
			t.Fatal(mode)
		}
	}
	if _, err := os.Stat(cfg.DBPath); !os.IsNotExist(err) {
		t.Fatal("disabled API touched storage")
	}
	AppConfig.DeveloperAPI = cfg
	boot := func() *tokenStore {
		store := configuredTokenStore(AppConfig.DeveloperAPI)
		if store == nil {
			t.Fatal("database failed to open")
		}
		h = newHandler(nil, previewLimiter(), store)
		return store
	}
	store := boot()
	for _, path := range []string{"/admin/tokens", "/admin/tokens.js", "/admin/tokens.css"} {
		res := get(path)
		hdr := res.Header()
		if res.Code != 200 || hdr.Get("Access-Control-Allow-Origin") != "" || hdr.Get("Cache-Control") != "no-store" ||
			!strings.Contains(hdr.Get("Content-Security-Policy"), "frame-ancestors 'none'") ||
			strings.Contains(res.Body.String(), AppConfig.GAID) || strings.Contains(res.Body.String(), cfg.AdminKeySHA256) {
			t.Fatal("unsafe admin resource", path)
		}
	}
	for _, path := range []string{"/adminui/tokens.html", "/zh/admin/tokens", "/data/dmcheck-tokens.sqlite"} {
		if get(path).Code != 404 {
			t.Error("asset escaped admin route", path)
		}
	}
	for _, path := range []string{"/api.html", "/zh/api.html"} {
		html := get(path).Body.String()
		if !strings.Contains(html, "https://example.org/contact?lang=en&amp;site=one") || strings.Contains(html, "/admin/") || strings.Contains(html, cfg.AdminKeySHA256) {
			t.Fatal("incorrect public playground")
		}
		if !strings.Contains(html, "Only configured suffixes") || !strings.Contains(html, "Per-token request") {
			t.Fatal("missing suffix or quota policy")
		}
	}

	AppConfig.DeveloperAPI.PrivateBeta = true
	AppConfig.DeveloperAPI.TLDs = []string{"*"}
	AppConfig.DeveloperAPI.BatchOnly = true
	AppConfig.DeveloperAPI.MaxBatch = 12
	h = newHandler(nil, previewLimiter(), store)
	for _, tt := range []struct{ path, language, notice string }{
		{"/api.html", "", "private beta"},
		{"/api.html", "zh-CN,zh;q=0.9,en;q=0.8", "正在内测，尚未正式对外开放"},
		{"/zh/api.html", "en", "正在内测"},
		{"/api.html", "fr-FR", "not yet open to the public"},
		{"/ja/api.html", "zh", "クローズドベータ"},
		{"/ko/api.html", "", "비공개 베타"},
		{"/es/api.html", "", "beta privada"},
	} {
		req := httptest.NewRequest("GET", testAdminOrigin+tt.path, nil)
		req.Header.Set("Accept-Language", tt.language)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		body := res.Body.String()
		if !strings.Contains(body, "up to 12 domains per request. All suffixes are accepted. There are no per-token quotas.") {
			t.Errorf("wrong live limits for %s", tt.path)
		}
		if res.Code != 200 || !strings.Contains(body, tt.notice) || !strings.Contains(body, "connect-src 'none'") || strings.Contains(body, "example.org/contact") || strings.Contains(body, "Contact the operator") || strings.Contains(body, "/admin/") || strings.Contains(body, "<!--API_") {
			t.Errorf("unexpected private beta page for %s [%s]", tt.path, tt.language)
		}
	}
	if html := get("/openapi.json").Body.String(); strings.Contains(html, "Contact the site") || strings.Contains(html, "example.org/contact") {
		t.Error("OpenAPI must not advertise token issuance")
	}

	cookie, csrf := adminLogin(t, h, nil)
	created := checkAdmin(t, h, adminRequest("POST", "tokens", testAdminIssue, cookie, csrf), 201)
	var issued struct {
		Token  string
		Record tokenRecord
	}
	if json.Unmarshal(created.Body.Bytes(), &issued) != nil || issued.Token == "" {
		t.Fatal("failed to issue token")
	}
	call := func(status int) {
		req := developerRequestAs(issued.Token, "{\"domains\":[\"sample.com\"]}")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != status || strings.Contains(res.Body.String(), issued.Token) {
			t.Fatalf("check status %d, want %d", res.Code, status)
		}
	}
	call(200)
	res := checkAdmin(t, h, adminRequest("GET", "tokens", "", cookie, ""), 200)
	if strings.Contains(res.Body.String(), issued.Token) || !strings.Contains(res.Body.String(), issued.Record.Tail) || strings.Contains(res.Body.String(), "\"last_used_at\":null") {
		t.Fatal("bad usage record")
	}
	store.Close()
	call(503)
	if get("/").Code != 200 || get("/zh/faq.html").Code != 200 {
		t.Fatal("website unavailable")
	}
	AppConfig.DeveloperAPI.PrivateBeta = false
	AppConfig.DeveloperAPI.Contact = ""
	store = boot()
	if page := get("/api.html").Body.String(); strings.Contains(page, "example.org/contact") || strings.Contains(page, "private beta") {
		t.Fatal("stale contact")
	}
	checkAdmin(t, h, adminRequest("GET", "tokens", "", cookie, ""), 401)
	call(200)
	cookie, csrf = adminLogin(t, h, nil)
	checkAdmin(t, h, adminRequest("POST", fmt.Sprintf("tokens/%d/revoke", issued.Record.ID), "{}", cookie, csrf), 204)
	call(401)
	store.Close()
	store = boot()
	defer store.Close()
	call(401)
}
