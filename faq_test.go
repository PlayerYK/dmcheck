package main

import (
	"encoding/json"
	"encoding/xml"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

type faqSchemaForTest struct {
	Context    string `json:"@context"`
	Type       string `json:"@type"`
	InLanguage string `json:"inLanguage"`
	MainEntity []struct {
		Type           string `json:"@type"`
		Name           string `json:"name"`
		AcceptedAnswer struct {
			Type string `json:"@type"`
			Text string `json:"text"`
		} `json:"acceptedAnswer"`
	} `json:"mainEntity"`
}

var faqJSONScriptForTest = regexp.MustCompile(`(?s)<script type="application/ld\+json">\s*(.*?)\s*</script>`)

func buildFAQPagesForTest(t *testing.T) fs.FS {
	t.Helper()
	originalConfig, originalHome, originalFAQ := AppConfig, langPages, faqPages
	t.Cleanup(func() {
		AppConfig, langPages, faqPages = originalConfig, originalHome, originalFAQ
	})
	AppConfig.SiteURL = "https://example.test"
	AppConfig.AppVersion = "test"
	AppConfig.GAID = "G-FAQ-TEST"
	sfs, err := fs.Sub(staticFiles, "static")
	if err != nil {
		t.Fatal(err)
	}
	buildLangPages(sfs)
	return sfs
}

func TestFAQRoutesRenderTranslatedContentAndSEO(t *testing.T) {
	sfs := buildFAQPagesForTest(t)
	handler := langMiddleware(http.FileServer(http.FS(sfs)))
	locales := []struct {
		lang, htmlLang, path, home string
	}{
		{"en", "en", "/faq.html", "/"},
		{"zh", "zh-CN", "/zh/faq.html", "/zh/"},
		{"ja", "ja", "/ja/faq.html", "/ja/"},
		{"ko", "ko", "/ko/faq.html", "/ko/"},
		{"es", "es", "/es/faq.html", "/es/"},
	}
	expectedQuestions := [][2]string{
		{"faqWhat", "faqWhatAnswer"}, {"faqFree", "faqFreeAnswer"},
		{"faqUnknown", "faqUnknownAnswer"}, {"faqAvailableReal", "faqAvailableRealAnswer"},
		{"faqPrices", "faqPricesAnswer"}, {"faqTLDs", "faqTLDsAnswer1"},
		{"faqSource", "faqSourceAnswer"}, {"faqCache", "faqCacheAnswer"},
		{"faqScreenshot", "faqScreenshotAnswer"}, {"faqPrivacy", "faqPrivacyAnswer"},
		{"faqAPI", "faqAPIAnswer"},
	}
	for _, locale := range locales {
		t.Run(locale.lang, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, locale.path, nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatalf("FAQ response = %d %q", w.Code, w.Header().Get("Content-Type"))
			}
			body := w.Body.String()
			if strings.Contains(body, "{{") {
				t.Fatal("FAQ response contains unresolved template placeholders")
			}
			if strings.Contains(body, "googletagmanager.com") {
				t.Error("FAQ must preserve its existing behavior without Analytics injection")
			}
			for _, want := range []string{
				`<html lang="` + locale.htmlLang + `"`,
				`<link rel="canonical" href="https://example.test` + locale.path + `">`,
				`<a href="` + locale.home + `" class="back">`,
				`href="` + locale.path + `" lang="` + locale.htmlLang + `" hreflang="` + locale.htmlLang + `" aria-current="page"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("FAQ is missing %q", want)
				}
			}
			if strings.Count(body, `aria-current="page"`) != 1 {
				t.Error("FAQ must mark exactly one current language")
			}
			for _, alternate := range locales {
				want := `<link rel="alternate" hreflang="` + alternate.htmlLang + `" href="https://example.test` + alternate.path + `">`
				if !strings.Contains(body, want) {
					t.Errorf("FAQ is missing reciprocal alternate %q", want)
				}
			}
			if !strings.Contains(body, `<link rel="alternate" hreflang="x-default" href="https://example.test/faq.html">`) {
				t.Error("FAQ is missing the English x-default alternate")
			}
			data, err := fs.ReadFile(sfs, "lang/"+locale.lang+".json")
			if err != nil {
				t.Fatal(err)
			}
			var tr map[string]string
			if err := json.Unmarshal(data, &tr); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"faqPageTitle", "faqPageDescription", "faqHeading", "faqBack", "faqUpdated", "faqLanguage"} {
				if tr[key] == "" || !strings.Contains(body, escapeHTML(tr[key])) {
					t.Errorf("FAQ is missing translated %s", key)
				}
			}
			scripts := faqJSONScriptForTest.FindAllStringSubmatch(body, -1)
			if len(scripts) != 1 {
				t.Fatalf("FAQ has %d JSON-LD scripts, want one", len(scripts))
			}
			var schema faqSchemaForTest
			if err := json.Unmarshal([]byte(scripts[0][1]), &schema); err != nil {
				t.Fatalf("invalid FAQ JSON-LD: %v", err)
			}
			if schema.Context != "https://schema.org" || schema.Type != "FAQPage" || schema.InLanguage != locale.htmlLang || len(schema.MainEntity) != 11 {
				t.Fatalf("unexpected FAQ schema identity or question count: %+v", schema)
			}
			for index, keys := range expectedQuestions {
				question := schema.MainEntity[index]
				if tr[keys[0]] == "" || tr[keys[1]] == "" {
					t.Fatalf("missing translation for %v", keys)
				}
				if question.Type != "Question" || question.Name != tr[keys[0]] || question.AcceptedAnswer.Type != "Answer" || question.AcceptedAnswer.Text != tr[keys[1]] {
					t.Errorf("JSON-LD question %d does not match its translated question and answer", index)
				}
				for _, key := range keys {
					if !strings.Contains(body, `data-i18n="`+key+`">`+escapeHTML(tr[key])+`</`) {
						t.Errorf("visible FAQ does not match JSON-LD translation %s", key)
					}
				}
			}
			home := string(langPages[locale.lang])
			if !strings.Contains(home, `href="`+locale.path+`"`) {
				t.Errorf("home page does not link to the local FAQ %s", locale.path)
			}
			for _, key := range []string{"seoLead", "tldToggle"} {
				if tr[key] == "" || !strings.Contains(home, `data-i18n="`+key+`">`+escapeHTML(tr[key])+`<`) {
					t.Errorf("initial home page HTML is missing translated %s", key)
				}
			}
		})
	}
}

func TestFAQPrivateBetaAnswers(t *testing.T) {
	sfs := buildFAQPagesForTest(t)
	AppConfig.DeveloperAPI = developerConfig("com")
	buildLangPages(sfs)
	normal := faqPages
	AppConfig.DeveloperAPI.PrivateBeta = true
	buildLangPages(sfs)
	for _, lang := range allLangs {
		data, err := fs.ReadFile(sfs, "lang/"+lang+".json")
		if err != nil {
			t.Fatal(err)
		}
		var tr map[string]string
		if err := json.Unmarshal(data, &tr); err != nil {
			t.Fatal(err)
		}
		answer := tr["faqAPIPrivateBetaAnswer"]
		if answer == "" || strings.Contains(string(normal[lang]), answer) {
			t.Fatalf("%s: missing or unconditional private beta answer", lang)
		}
		body := string(faqPages[lang])
		if !strings.Contains(body, `data-i18n="faqAPIAnswer">`+escapeHTML(answer)+`</p>`) ||
			strings.Contains(body, tr["faqAPIAnswer"]) || strings.Contains(strings.ToLower(body), "token") {
			t.Errorf("%s: unexpected public API information", lang)
		}
		script := faqJSONScriptForTest.FindStringSubmatch(body)
		var schema faqSchemaForTest
		if len(script) != 2 || json.Unmarshal([]byte(script[1]), &schema) != nil {
			t.Fatalf("%s: missing or invalid JSON-LD", lang)
		}
		match := false
		for _, question := range schema.MainEntity {
			if question.Name == tr["faqAPI"] && question.AcceptedAnswer.Text == answer {
				match = true
			}
		}
		if !match {
			t.Errorf("%s: private beta FAQ and JSON-LD differ", lang)
		}
	}
}

func TestFAQJSONLDEscapesScriptContent(t *testing.T) {
	tr := map[string]string{}
	for _, keys := range faqTranslationKeys {
		tr[keys[0]] = `A "quoted" question & <tag>`
		tr[keys[1]] = "Text with a newline\nand </script><script>alert('test')</script> 日本語"
	}
	encoded := faqJSONLD(tr, "ja")
	if strings.Contains(encoded, "</script>") || !strings.Contains(encoded, `\u003c/script\u003e`) {
		t.Fatal("JSON-LD must escape HTML script terminators")
	}
	var decoded faqSchemaForTest
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("JSON-LD cannot round-trip quotes and newlines: %v", err)
	}
	if len(decoded.MainEntity) != 11 || decoded.MainEntity[0].Name != tr["faqWhat"] || decoded.MainEntity[0].AcceptedAnswer.Text != tr["faqWhatAnswer"] {
		t.Fatal("JSON-LD changed the translated text")
	}
}

func TestFAQRoutingPreservesLegalPages(t *testing.T) {
	handler := langMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.URL.Path))
	}))
	for _, test := range []struct{ path, want string }{
		{"/privacy.html", "/privacy.html"}, {"/tos.html", "/tos.html"},
		{"/zh/privacy.html", "/privacy.html"}, {"/es/tos.html", "/tos.html"},
		{"/ja/legal.css", "/legal.css"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, test.path, nil))
		if w.Code != http.StatusOK || w.Body.String() != test.want {
			t.Errorf("%s routed to %d %q, want %q", test.path, w.Code, w.Body.String(), test.want)
		}
	}
}

func TestSitemapContainsAllLocalizedFAQPages(t *testing.T) {
	data, err := staticFiles.ReadFile("static/sitemap.xml")
	if err != nil {
		t.Fatal(err)
	}
	var sitemap struct {
		URLs []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(data, &sitemap); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, entry := range sitemap.URLs {
		counts[entry.Loc]++
	}
	for _, path := range []string{"/faq.html", "/zh/faq.html", "/ja/faq.html", "/ko/faq.html", "/es/faq.html", "/privacy.html", "/tos.html"} {
		if got := counts["https://dmcheck.app"+path]; got != 1 {
			t.Errorf("sitemap has %d entries for %s, want one", got, path)
		}
	}
}
