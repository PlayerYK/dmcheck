package main

import (
	"encoding/json"
	"encoding/xml"
	"html"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"strings"
	"testing"
)

func TestSiteURLMetadata(t *testing.T) {
	original, home, faq := AppConfig, langPages, faqPages
	t.Cleanup(func() { AppConfig, langPages, faqPages = original, home, faq })
	for _, test := range []struct{ name, configured, base string }{
		{"default", defaultRuntimeConfig().SiteURL, "https://dmcheck.app"},
		{"self-hosted", "http://example.test:3300///", "http://example.test:3300"},
		{"escaped path", "https://example.test/a&b/", "https://example.test/a&b"},
		{"invalid", "https://user@example.test", "https://dmcheck.app"},
	} {
		t.Run(test.name, func(t *testing.T) {
			AppConfig = defaultRuntimeConfig()
			AppConfig.SiteURL = test.configured
			AppConfig.AppVersion = "test"
			handler := newHandler(nil, previewLimiter(), nil)
			request := func(method, route string) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				r := httptest.NewRequest(method, "https://unrelated.test"+route, nil)
				r.Header.Set("X-Forwarded-Host", "forwarded.test")
				handler.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("%s %s returned %d", method, route, w.Code)
				}
				return w
			}
			file := func(route string) string {
				t.Helper()
				get := request(http.MethodGet, route)
				head := request(http.MethodHead, route)
				wantType := mime.TypeByExtension(path.Ext(route))
				if get.Header().Get("Content-Type") != wantType || head.Header().Get("Content-Type") != wantType ||
					head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) {
					t.Errorf("%s: unexpected GET/HEAD responses: %v / %v", route, get.Header(), head.Header())
				}
				return get.Body.String()
			}
			if got := file("/robots.txt"); got != "User-agent: *\nAllow: /\n\nSitemap: "+test.base+"/sitemap.xml\n" {
				t.Errorf("unexpected robots.txt: %q", got)
			}
			var sitemap struct {
				Locations []string `xml:"url>loc"`
			}
			if err := xml.Unmarshal([]byte(file("/sitemap.xml")), &sitemap); err != nil {
				t.Fatal(err)
			}
			locations := make(map[string]int)
			for _, loc := range sitemap.Locations {
				locations[loc]++
			}
			paths := []string{"/privacy.html", "/tos.html"}
			for _, lang := range allLangs {
				paths = append(paths, languageHomePath(lang), faqPath(lang))
			}
			if len(sitemap.Locations) != len(paths) {
				t.Errorf("unexpected sitemap length: %v", sitemap.Locations)
			}
			for _, route := range paths {
				if locations[test.base+route] != 1 {
					t.Errorf("expected one sitemap entry for %s%s", test.base, route)
				}
				page := request(http.MethodGet, route).Body.String()
				canonical := `<link rel="canonical" href="` + html.EscapeString(test.base+route) + `">`
				if !strings.Contains(page, canonical) || strings.Count(page, `rel="canonical"`) != 1 {
					t.Errorf("%s: expected %s", route, canonical)
				}
			}
			for _, legal := range []string{"/privacy.html", "/tos.html"} {
				if file("/zh"+legal) != file(legal) {
					t.Errorf("locale alias changed %s", legal)
				}
			}
			script := faqJSONScriptForTest.FindStringSubmatch(string(langPages["zh"]))
			var data struct {
				Graph []struct{ URL string } `json:"@graph"`
			}
			if len(script) != 2 || json.Unmarshal([]byte(script[1]), &data) != nil || len(data.Graph) != 2 ||
				data.Graph[0].URL != test.base+"/" || data.Graph[1].URL != test.base+"/zh/" {
				t.Errorf("unexpected home JSON-LD URLs: %+v", data.Graph)
			}
		})
	}
}

func TestInvalidSiteURLFallback(t *testing.T) {
	original := AppConfig
	t.Cleanup(func() { AppConfig = original })
	for _, raw := range []string{
		"", "example.test", "javascript:alert(1)", "https://", "https://user@example.test",
		"https://example.test?query", "https://example.test/#fragment", "https://example.test:65536",
		"https://example.test/\nDisallow: /", `https://example.test/"><script>`,
	} {
		AppConfig.SiteURL = raw
		if configuredSiteURL() != nil || siteBaseURL() != defaultRuntimeConfig().SiteURL {
			t.Errorf("did not reject %q", raw)
		}
	}
}
