package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	testAdminOrigin = "https://domains.test"
	testAdminKey    = "test-admin-key"
	testAdminLogin  = `{"key":"` + testAdminKey + `"}`
	testAdminIssue  = `{"note":"  用户甲  ","request_id":"fedcba98765432100123456789abcdef"}`
)

func setupTokenAdmin(t *testing.T) *tokenAdmin {
	t.Helper()
	store, err := openTokenStore(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	sum := sha256.Sum256([]byte(testAdminKey))
	return newTokenAdmin(hex.EncodeToString(sum[:]), store).(*tokenAdmin)
}

func adminRequest(method, path, body string, cookie *http.Cookie, csrf string) *http.Request {
	req := httptest.NewRequest(method, testAdminOrigin+"/admin/api/"+path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Origin", testAdminOrigin)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return req
}

func checkAdmin(t *testing.T, h http.Handler, req *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != status || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s: got status %d, cache %q, want %d no-store", req.Method, req.URL.Path, res.Code, res.Header().Get("Cache-Control"), status)
	}
	if status >= 400 {
		var msg ErrorResponse
		if err := json.Unmarshal(res.Body.Bytes(), &msg); err != nil || msg.Error == "" {
			t.Fatalf("expected an error code for %s", req.URL.Path)
		}
	}
	if strings.Contains(res.Body.String(), testAdminKey) {
		t.Fatal("response exposed admin key")
	}
	return res
}

func adminLogin(t *testing.T, h http.Handler, old *http.Cookie) (*http.Cookie, string) {
	t.Helper()
	res := checkAdmin(t, h, adminRequest("POST", "login", testAdminLogin, old, ""), 200)
	var data struct {
		CSRF      string
		ExpiresIn int `json:"expires_in"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil || data.CSRF == "" || data.ExpiresIn < 1 || data.ExpiresIn > 1800 || len(res.Result().Cookies()) != 1 {
		t.Fatal("expected CSRF token and one cookie")
	}
	c := res.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.MaxAge != 1800 ||
		!strings.HasPrefix(c.Name, "__Host-") || c.Path != "/" || c.Domain != "" ||
		c.Value == "" || c.Value == data.CSRF || strings.Contains(res.Body.String(), c.Value) {
		t.Fatal("invalid session cookie or leaked session ID")
	}
	return c, data.CSRF
}

func TestTokenAdminLifecycle(t *testing.T) {
	h := setupTokenAdmin(t)
	for _, req := range []*http.Request{
		adminRequest("GET", "session", "", nil, ""),
		adminRequest("GET", "tokens", "", nil, ""),
		adminRequest("POST", "tokens", testAdminIssue, nil, ""),
		adminRequest("POST", "tokens/1/revoke", "{}", nil, ""),
		adminRequest("POST", "logout", "{}", nil, ""),
	} {
		req.Header.Set("Authorization", "Bearer "+testAdminKey)
		checkAdmin(t, h, req, 401)
	}

	c, csrf := adminLogin(t, h, nil)
	res := checkAdmin(t, h, adminRequest("GET", "session", "", c, ""), 200)
	if !strings.Contains(res.Body.String(), csrf) || !strings.Contains(res.Body.String(), `"expires_in":`) {
		t.Fatal("session did not recover its CSRF token")
	}
	res = checkAdmin(t, h, adminRequest("GET", "tokens", "", c, ""), 200)
	if strings.TrimSpace(res.Body.String()) != `{"tokens":[]}` {
		t.Fatal("expected empty list")
	}
	res = checkAdmin(t, h, adminRequest("POST", "tokens", testAdminIssue, c, csrf), 201)
	var issued struct {
		Token  string
		Record tokenRecord
	}
	if err := json.Unmarshal(res.Body.Bytes(), &issued); err != nil || issued.Token == "" ||
		issued.Record.Note != "用户甲" || issued.Record.ID < 1 || issued.Record.Tail == "" || !strings.HasSuffix(issued.Token, issued.Record.Tail) {
		t.Fatal("expected a new token and trimmed metadata")
	}
	devCookie := *c
	devCookie.Value = issued.Token
	checkAdmin(t, h, adminRequest("GET", "tokens", "", &devCookie, ""), 401)
	checkAdmin(t, h, adminRequest("POST", "login", fmt.Sprintf(`{"key":%q}`, issued.Token), nil, ""), 401)
	retry := strings.ReplaceAll(testAdminIssue, "abcdef", "ABCDEF")
	res = checkAdmin(t, h, adminRequest("POST", "tokens", retry, c, csrf), 409)
	if strings.Contains(res.Body.String(), issued.Token) {
		t.Fatal("duplicate request exposed the issued token")
	}
	revoke := fmt.Sprintf("tokens/%d/revoke", issued.Record.ID)
	checkAdmin(t, h, adminRequest("POST", revoke, "{}", c, csrf), 204)
	checkAdmin(t, h, adminRequest("POST", revoke, "{}", c, csrf), 404)
	res = checkAdmin(t, h, adminRequest("GET", "tokens", "", c, ""), 200)
	var list struct{ Tokens []tokenRecord }
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil || len(list.Tokens) != 1 ||
		list.Tokens[0].RevokedAt == nil || list.Tokens[0].Tail != issued.Record.Tail || strings.Contains(res.Body.String(), issued.Token) {
		t.Fatal("list should only include the revoked token's metadata")
	}
	res = checkAdmin(t, h, adminRequest("POST", "logout", "{}", c, csrf), 204)
	if cookies := res.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatal("logout must clear the session cookie")
	}
	checkAdmin(t, h, adminRequest("GET", "session", "", c, ""), 401)
}

func TestTokenAdminSessionSecurity(t *testing.T) {
	h := setupTokenAdmin(t)
	c, csrf := adminLogin(t, h, nil)
	other, otherCSRF := adminLogin(t, h, nil)
	for _, tc := range []struct{ path, body string }{
		{"login", testAdminLogin}, {"logout", "{}"}, {"tokens", testAdminIssue}, {"tokens/1/revoke", "{}"},
	} {
		for _, origin := range []string{"", "null", "http://domains.test", "https://elsewhere.test", testAdminOrigin + ":8080"} {
			req := adminRequest("POST", tc.path, tc.body, c, csrf)
			req.Header.Del("Origin")
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			checkAdmin(t, h, req, 403)
		}
		if tc.path != "login" {
			checkAdmin(t, h, adminRequest("POST", tc.path, tc.body, c, ""), 403)
			checkAdmin(t, h, adminRequest("POST", tc.path, tc.body, c, otherCSRF), 403)
		}
		req := adminRequest("POST", tc.path, tc.body, c, csrf)
		req.Header.Set("Content-Type", "text/plain")
		checkAdmin(t, h, req, 415)
	}
	req := adminRequest("GET", "tokens", "", c, "")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	checkAdmin(t, h, req, 403)
	newCookie, newCSRF := adminLogin(t, h, c)
	if c.Value == newCookie.Value || csrf == newCSRF {
		t.Fatal("session should rotate on login")
	}
	checkAdmin(t, h, adminRequest("GET", "session", "", c, ""), 401)
	checkAdmin(t, h, adminRequest("GET", "session", "", other, ""), 200)
}

func TestTokenAdminExpiryAndLoginRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// These operations never reach SQLite, so the clock can be advanced safely.
		sum := sha256.Sum256([]byte(testAdminKey))
		h := newTokenAdmin(hex.EncodeToString(sum[:]), &tokenStore{}).(*tokenAdmin)
		c, csrf := adminLogin(t, h, nil)
		badLogin := func(status int) {
			checkAdmin(t, h, adminRequest("POST", "login", `{"key":"wrong"}`, nil, ""), status)
		}
		for i := 0; i < adminLoginBurst; i++ {
			badLogin(401)
		}
		time.Sleep(59 * time.Second)
		badLogin(429)
		time.Sleep(time.Second)
		badLogin(401)
		badLogin(429)
		time.Sleep(28 * time.Minute)
		res := checkAdmin(t, h, adminRequest("GET", "session", "", c, ""), 200)
		if !strings.Contains(res.Body.String(), `"expires_in":60`) {
			t.Fatal("reading the session must not extend its expiry")
		}
		time.Sleep(time.Minute)
		checkAdmin(t, h, adminRequest("POST", "logout", "{}", c, csrf), 401)
		adminLogin(t, h, nil)
		if len(h.failures) != 0 {
			t.Fatal("recovered rate limiter should release idle entries")
		}
	})
}

func TestTokenAdminValidation(t *testing.T) {
	h := setupTokenAdmin(t)
	checkAdmin(t, newTokenAdmin("", h.store), adminRequest("POST", "login", testAdminLogin, nil, ""), 404)
	checkAdmin(t, h, adminRequest("GET", "login", "", nil, ""), 405)
	c, csrf := adminLogin(t, h, nil)
	checkAdmin(t, h, adminRequest("DELETE", "tokens", "", c, ""), 405)
	checkAdmin(t, h, adminRequest("GET", "unknown", "", c, ""), 404)
	for _, body := range []string{
		"null", "{}", "[]", "{", testAdminIssue + "{}", strings.Repeat(" ", 4096) + testAdminIssue,
		`{"note":"x","note":"y","request_id":"00000000000000000000000000000000"}`,
		`{"note":"x","request_id":"00"}`,
		`{"note":"x","request_id":"gggggggggggggggggggggggggggggggg"}`,
		`{"note":"x","request_id":null}`,
		`{"note":"x","request_id":"00000000000000000000000000000000","extra":"attr"}`,
		strings.Replace(testAdminIssue, "用户甲", "  ", 1),
		strings.Replace(testAdminIssue, "用户甲", strings.Repeat("名", 81), 1),
	} {
		checkAdmin(t, h, adminRequest("POST", "tokens", body, c, csrf), 400)
	}
	checkAdmin(t, h, adminRequest("POST", "tokens", strings.Replace(testAdminIssue, "用户甲", strings.Repeat("名", 80), 1), c, csrf), 201)
	checkAdmin(t, h, adminRequest("POST", "tokens/+1/revoke", "{}", c, csrf), 404)
	checkAdmin(t, h, adminRequest("POST", "tokens/1/revoke", "null", c, csrf), 400)
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	checkAdmin(t, h, adminRequest("POST", "tokens", testAdminIssue, c, csrf), 503)
	checkAdmin(t, h, adminRequest("GET", "tokens", "", c, ""), 503)
	checkAdmin(t, h, adminRequest("POST", "tokens/1/revoke", "{}", c, csrf), 503)
}

func TestTokenAdminTransport(t *testing.T) {
	h := setupTokenAdmin(t)
	proxy := adminRequest("GET", "session", "", nil, "")
	proxy.TLS, proxy.RemoteAddr = nil, "127.0.0.1:1"
	proxy.Header.Set("X-Forwarded-Proto", "https")
	proxy.Header.Set("X-Forwarded-For", "192.0.2.1")
	if _, ip := adminTransport(proxy); ip != "127.0.0.1" {
		t.Fatal("forwarded chain cannot override peer without X-Real-IP")
	}
	for _, tc := range []struct {
		host, peer, forwarded string
		status                int
		secure                bool
	}{
		{"127.0.0.1:3301", "127.0.0.1:1", "", 200, false},
		{"localhost:3301", "[::1]:1", "", 200, false},
		{"[::1]", "[::1]:1", "", 200, false},
		{"domains.test", "127.0.0.1:1", "https", 200, true},
		{"domains.test", "127.0.0.1:1", "http", 403, false},
		{"domains.test", "127.0.0.1:1", "", 403, false},
		{"localhost", "192.0.2.1:1", "", 403, false},
		{"domains.test", "192.0.2.1:1", "https", 403, false},
	} {
		req := adminRequest("POST", "login", testAdminLogin, nil, "")
		req.TLS, req.RemoteAddr, req.Host = nil, tc.peer, tc.host
		req.Header.Set("X-Forwarded-Proto", tc.forwarded)
		req.Header.Set("X-Real-IP", "192.0.2.3")
		if tc.forwarded == "https" {
			req.Header.Set("Origin", "https://"+tc.host)
		} else {
			req.Header.Set("Origin", "http://"+tc.host)
		}
		res := checkAdmin(t, h, req, tc.status)
		if tc.status == 200 {
			c := res.Result().Cookies()[0]
			if c.Secure != tc.secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
				t.Fatal("unexpected cookie transport")
			}
		}
	}
}

func TestTokenAdminLoginLimits(t *testing.T) {
	h := setupTokenAdmin(t)
	for i := 0; i < adminLoginBurst; i++ {
		req := adminRequest("POST", "login", `{"key":"wrong"}`, nil, "")
		req.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", i+1))
		checkAdmin(t, h, req, 401)
	}
	res := checkAdmin(t, h, adminRequest("POST", "login", testAdminLogin, nil, ""), 429)
	if res.Header().Get("Retry-After") == "" {
		t.Fatal("expected retry guidance")
	}
	for i := 0; i < maxAdminSessions+1; i++ {
		req := adminRequest("POST", "login", testAdminLogin, nil, "")
		req.RemoteAddr = "192.0.2.10:1"
		checkAdmin(t, h, req, 200)
	}
	if len(h.sessions) > maxAdminSessions {
		t.Fatal("session map is unbounded")
	}
	for i := 0; i < 2*maxAdminLoginIPs; i++ {
		h.allowLogin(fmt.Sprintf("2001:db8::%x", i), false)
	}
	if len(h.failures) > maxAdminLoginIPs+1 {
		t.Fatal("rate limiter IP map is unbounded")
	}
}
