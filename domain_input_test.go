package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestDomainInputValidation(t *testing.T) {
	maxDomain := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	tests := []struct {
		domain string
		valid  bool
	}{
		{"example.com", true},
		{"example.co.uk", true},
		{"example.com.au", true},
		{"My-Project.CO.UK", true},
		{maxDomain, true},
		{maxDomain + "d", false},
		{"example", false},
		{"example..co.uk", false},
		{".example.com", false},
		{"example.com.", false},
		{"-example.co.uk", false},
		{"example.co-.uk", false},
		{strings.Repeat("a", 64) + ".com", false},
		{"https://example.co.uk", false},
		{"example.co.uk/path", false},
		{"example\r\n.com", false},
		{"例子.com", false},
	}
	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			if got := isValidDomainName(tt.domain); got != tt.valid {
				t.Fatalf("isValidDomainName(%q) = %v, want %v", tt.domain, got, tt.valid)
			}
		})
	}
}

func TestSearchTLDsSupportsCompoundSuffixes(t *testing.T) {
	got, err := searchTLDs("example", " .CO.UK,com.au,co.uk,com,, ")
	want := []string{"co.uk", "com.au", "com"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("searchTLDs = %v, %v; want %v, nil", got, err, want)
	}
	for _, raw := range []string{"co..uk", "co-.uk", "co.uk/path", ".", "co.uk\r\ncom", strings.Repeat("a", 64) + ".uk"} {
		if _, err := searchTLDs("example", raw); err == nil {
			t.Errorf("searchTLDs accepted invalid suffix %q", raw)
		}
	}
	longSuffix := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 62)
	if _, err := searchTLDs(strings.Repeat("x", 63), longSuffix); err == nil {
		t.Fatal("searchTLDs accepted a combined domain longer than 253 characters")
	}
}

func TestSearchRejectsMalformedDomainsBeforeLookup(t *testing.T) {
	for _, query := range []url.Values{
		{"keyword": {"example..co.uk"}},
		{"keyword": {"https://example.co.uk"}},
		{"keyword": {"example"}, "tlds": {"co..uk"}},
		{"keyword": {"example"}, "tlds": {"co.uk/path"}},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/search?"+query.Encode(), nil)
		handleSearch(nil)(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("query %s status = %d, want 400", query.Encode(), w.Code)
		}
	}
}

func TestWhoisPreviewValidatesCompoundDomains(t *testing.T) {
	for _, tt := range []struct {
		domain string
		status int
	}{
		{"example.co.uk", http.StatusNoContent},
		{"example.com.au", http.StatusNoContent},
		{"example..co.uk", http.StatusBadRequest},
		{"example.co-.uk", http.StatusBadRequest},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/whois/"+tt.domain+"?preview=true", nil)
		handleWhois(nil)(w, r)
		if w.Code != tt.status {
			t.Errorf("preview %s status = %d, want %d", tt.domain, w.Code, tt.status)
		}
	}
	// The live endpoint must reject malformed input before making any lookup.
	w := httptest.NewRecorder()
	handleWhois(nil)(w, httptest.NewRequest(http.MethodGet, "/api/whois/example..co.uk", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("live malformed WHOIS status = %d, want 400", w.Code)
	}
}

func TestCompoundSuffixUsesFinalRegistryTLD(t *testing.T) {
	for domain, want := range map[string]string{
		"example.co.uk":  "uk",
		"example.com.au": "au",
		"example.com":    "com",
		"Example.CO.UK":  "uk",
	} {
		if got := registryTLD(domain); got != want {
			t.Errorf("registryTLD(%q) = %q, want %q", domain, got, want)
		}
	}
}
