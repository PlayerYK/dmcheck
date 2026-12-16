package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPreviewRequestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Use the fake clock without starting the perpetual cleanup loop.
		rl := &RateLimiter{visitors: make(map[string]*visitor), r: 1, burst: 1}
		handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/preview" {
				w.WriteHeader(http.StatusBadRequest) // Invalid body or method.
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		check := func(ip, method, path string, status int, retry string) {
			t.Helper()
			req := httptest.NewRequest(method, path, nil)
			req.RemoteAddr = ip + ":9000"
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != status || w.Header().Get("Retry-After") != retry {
				t.Fatalf("%s %s %s: got %d Retry-After %q, want %d %q",
					ip, method, path, w.Code, w.Header().Get("Retry-After"), status, retry)
			}
		}
		const ip = "192.0.2.1"
		check(ip, "POST", "/api/preview", 400, "")
		check(ip, "GET", "/api/preview?bad=1", 400, "")
		check(ip, "POST", "/api/preview", 429, "1")
		if !rl.getVisitor(ip).previewDomains.AllowN(time.Now(), 6) {
			t.Fatal("invalid previews consumed domain tokens")
		}
		check(ip, "GET", "/api/search", 200, "")
		check(ip, "GET", "/api/whois/example.com", 429, "1")
		check(ip, "POST", developerAPIPath, 200, "")
		check("192.0.2.2", "GET", "/api/whois/example.com", 200, "")
		check("192.0.2.2", "POST", "/api/preview", 400, "")
		time.Sleep(time.Second)
		check(ip, "POST", "/api/preview", 400, "")
		check(ip, "POST", "/api/preview", 429, "1")
		check(ip, "GET", "/api/whois/example.com", 200, "")
	})
}

func TestWebCapacityIsSharedAcrossIPsAndReleasedOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original, resolver, home, faq := AppConfig, defaultResolver, langPages, faqPages
		t.Cleanup(func() {
			AppConfig, defaultResolver, langPages, faqPages = original, resolver, home, faq
		})
		AppConfig = defaultRuntimeConfig()
		AppConfig.AppVersion = "test"
		defaultResolver = localResolver(t)
		defaultResolver.rdap = func(ctx context.Context, name string, _ time.Duration) (DomainResult, error) {
			<-ctx.Done()
			return DomainResult{}, ctx.Err()
		}
		rl := &RateLimiter{visitors: make(map[string]*visitor), r: 2, burst: 5}
		h := newHandler(nil, rl, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		send := func(ctx context.Context, id int, path string) *httptest.ResponseRecorder {
			req := httptest.NewRequestWithContext(ctx, "GET", path, nil)
			req.RemoteAddr = fmt.Sprintf("192.0.2.%d:9000", id)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w
		}
		const path = "/api/search?keyword=test&tlds=app&stream=true"
		for i := range 4 {
			go send(ctx, i+1, path)
		}
		synctest.Wait()
		w := send(t.Context(), 5, path)
		if w.Code != 503 || w.Header().Get("Retry-After") == "" || strings.Contains(w.Header().Get("Content-Type"), "event-stream") {
			t.Fatalf("busy search should fail before SSE: %d %v", w.Code, w.Header())
		}
		if w := send(t.Context(), 6, "/api/whois/test.io"); w.Code != 200 {
			t.Fatalf("saturated search also blocked details: %d", w.Code)
		}
		cancel()
		synctest.Wait()
		w = send(t.Context(), 7, "/api/search?keyword=test&tlds=io&stream=true")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "event: done") {
			t.Fatalf("search capacity did not recover: %d %s", w.Code, w.Body.String())
		}
	})
}

func TestVisitorTableIsBounded(t *testing.T) {
	rl := &RateLimiter{visitors: make(map[string]*visitor), r: 1, burst: 1}
	first := rl.getVisitor("192.0.2.1")
	for i := range maxTrackedVisitors {
		rl.getVisitor(fmt.Sprintf("2001:db8::%x", i))
	}
	a, b := rl.getVisitor("192.0.2.2"), rl.getVisitor("192.0.2.3")
	if a != b || a == first || rl.getVisitor("192.0.2.1") != first || len(rl.visitors) > maxTrackedVisitors+1 {
		t.Fatal("overflow traffic must share one bucket without displacing existing visitors")
	}
	req := httptest.NewRequest("GET", "/api/search", nil)
	req.Header.Set("X-Real-IP", strings.Repeat("x", 1024))
	req.Header.Set("X-Forwarded-For", "invalid")
	req.RemoteAddr = "192.0.2.7:9999"
	if extractIP(req) != "192.0.2.7" {
		t.Fatal("invalid proxy values cannot be used as visitor keys")
	}
}

func TestPreviewDomainBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rl := &RateLimiter{visitors: make(map[string]*visitor), r: 1, burst: 1}
		const ip = "192.0.2.1"
		domains := rl.getVisitor(ip).previewDomains
		for range 6 {
			if !domains.Allow() {
				t.Fatal("expected six initial lookup tokens")
			}
		}
		if domains.Allow() || !rl.getVisitor("192.0.2.2").previewDomains.Allow() {
			t.Fatal("lookup tokens should be per IP")
		}
		time.Sleep(10 * time.Second)
		if !domains.AllowN(time.Now(), 3) || domains.Allow() {
			t.Fatal("expected exactly three domain tokens after ten seconds")
		}
	})
}
