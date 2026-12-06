package main

import (
	"net/http"
	"net/http/httptest"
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
