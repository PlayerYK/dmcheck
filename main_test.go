package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCanonicalHostRedirect(t *testing.T) {
	original := AppConfig
	t.Cleanup(func() { AppConfig = original })
	AppConfig.SiteURL = "https://dmcheck.app"

	handler := canonicalHostMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name     string
		request  string
		location string
	}{
		{"www root", "http://www.dmcheck.app/", "https://dmcheck.app/"},
		{"language path and query", "https://www.dmcheck.app/zh/?q=hello%20world&tlds=com%2Cai", "https://dmcheck.app/zh/?q=hello%20world&tlds=com%2Cai"},
		{"escaped path", "https://www.dmcheck.app/a%2Fb?q=%2F", "https://dmcheck.app/a%2Fb?q=%2F"},
		{"www host with port", "http://www.dmcheck.app:3300/faq.html", "https://dmcheck.app/faq.html"},
		{"case insensitive host", "https://WWW.DMCHECK.APP./zh/", "https://dmcheck.app/zh/"},
		{"scheme-relative looking path", "https://www.dmcheck.app//evil.example/path?x=1", "https://dmcheck.app//evil.example/path?x=1"},
		{"canonical host", "https://dmcheck.app/zh/", ""},
		{"local development", "http://localhost:3300/zh/", ""},
		{"local IP", "http://127.0.0.1:3300/", ""},
		{"unrelated host", "https://other.example/", ""},
		{"deceptive suffix", "https://www.dmcheck.app.evil.example/", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.request, nil)
			req.Header.Set("X-Forwarded-Host", "evil.example")
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			wantStatus := http.StatusNoContent
			if test.location != "" {
				wantStatus = http.StatusMovedPermanently
			}
			if recorder.Code != wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, wantStatus)
			}
			if got := recorder.Header().Get("Location"); got != test.location {
				t.Fatalf("Location = %q, want %q", got, test.location)
			}
		})
	}
}

func TestCanonicalHostUsesConfiguredOrigin(t *testing.T) {
	original := AppConfig
	t.Cleanup(func() { AppConfig = original })
	AppConfig.SiteURL = "http://example.test:3300"
	handler := canonicalHostMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "https://www.example.test/zh/?q=test", nil))
	if got := recorder.Header().Get("Location"); got != "http://example.test:3300/zh/?q=test" {
		t.Fatalf("Location = %q", got)
	}
}

func TestOptionalRoutes(t *testing.T) {
	original, home, faq := AppConfig, langPages, faqPages
	t.Cleanup(func() { AppConfig, langPages, faqPages = original, home, faq })
	AppConfig = defaultRuntimeConfig()
	AppConfig.AppVersion = "test"
	AppConfig.RedisAddr = ""
	AppConfig.InstantTLDs = []string{"com"}
	serve := func(h http.Handler, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	handler := newHandler(nil, previewLimiter(), nil)
	for _, path := range []string{"/api/preview", developerAPIPath} {
		w := serve(handler, "POST", path)
		if w.Code != 404 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("disabled %s: %d %v", path, w.Code, w.Header())
		}
	}
	for _, path := range []string{"/api.html", "/api.js", "/api.css", "/openapi.json"} {
		if w := serve(handler, "GET", path); w.Code != 200 {
			t.Errorf("offline documentation %s returned %d", path, w.Code)
		}
	}
	for _, lang := range allLangs {
		page := string(langPages[lang])
		if !strings.Contains(page, `data-mode="memory"`) || strings.Count(page, `id="resultsList"`) != 1 ||
			strings.Contains(page, "instantRows") || !strings.Contains(page, `href="/api.html"`) ||
			!strings.Contains(string(faqPages[lang]), `href="/api.html"`) {
			t.Errorf("%s missing localized preview or API docs", lang)
		}
	}
	AppConfig.InstantLive = true
	AppConfig.DeveloperAPI = developerConfig("com")
	AppConfig.DeveloperAPI.DBPath = t.TempDir() + "/tokens.sqlite"
	store := configuredTokenStore(AppConfig.DeveloperAPI)
	if store == nil {
		t.Fatal("expected token store")
	}
	t.Cleanup(func() { store.Close() })
	handler = newHandler(nil, previewLimiter(), store)
	if w := serve(handler, "POST", developerAPIPath); w.Code != 401 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("token-only API returned %d %v", w.Code, w.Header())
	}
	if w := serve(handler, "GET", "/api/preview"); w.Code != 405 {
		t.Fatalf("live preview route returned %d", w.Code)
	}
	req := httptest.NewRequest("POST", developerAPIPath, nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("cross-site API returned %d", rec.Code)
	}
}

func TestPreviewCacheStartupModes(t *testing.T) {
	cfg := defaultRuntimeConfig()
	cfg.InstantTLDs = []string{"com"}
	cfg.RedisAddr = ""
	if cacheClient(cfg) != nil || cfg.instantMode() != "memory" {
		t.Fatal("explicitly disabled Redis should keep previews in memory")
	}
	// No listener is required. A pending Redis startup should not permanently
	// disable previews or cause a fail-open registry lookup.
	cfg.RedisAddr = "127.0.0.1:0"
	client := cacheClient(cfg)
	if client == nil || cfg.instantMode() != "cache" {
		t.Fatal("cache-only startup must tolerate a late Redis server")
	}
	client.Close()
}
