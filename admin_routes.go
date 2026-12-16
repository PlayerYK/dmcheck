package main

import (
	"embed"
	"html"
	"log"
	"net/http"
	"strconv"
	"strings"
)

// Keep these assets out of the public file server, including localized URLs.
//
//go:embed adminui/*
var adminFiles embed.FS

func configuredTokenStore(api developerAPIConfig) *tokenStore {
	if !api.Enabled {
		return nil
	}
	if !api.enabled() {
		log.Print("Developer API disabled. Check API_ADMIN_KEY_SHA256, API_TLDS and API limits.")
		return nil
	}
	store, err := openTokenStore(api.DBPath)
	if err != nil {
		log.Print("Developer API disabled. Check API_DB_PATH, directory access and database permissions.")
		return nil
	}
	return store
}

func adminRoutes(digest string, store *tokenStore) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/admin/api/", newTokenAdmin(digest, store))
	asset := func(path, name, mime string) {
		content, err := adminFiles.ReadFile("adminui/" + name)
		if err != nil {
			panic(err)
		}
		mux.HandleFunc("GET /admin/"+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", mime+"; charset=utf-8")
			w.Write(content)
		})
	}
	asset("tokens", "tokens.html", "text/html")
	asset("tokens.js", "tokens.js", "text/javascript")
	asset("tokens.css", "tokens.css", "text/css")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		mux.ServeHTTP(w, r)
	})
}

// The playground is always an offline simulator. A private beta notice
// takes precedence over an operator's contact link in every language.
func playgroundMiddleware(next http.Handler, api developerAPIConfig, notices map[string]string) http.Handler {
	page, err := staticFiles.ReadFile("static/api.html")
	if err != nil {
		panic(err)
	}
	link := ""
	if api.Enabled && !api.PrivateBeta && api.Contact != "" {
		link = "<a class=\"api-link contact\" href=\"" + html.EscapeString(api.Contact) + "\" rel=\"noreferrer\">Contact the operator for a token ↗</a>"
	}
	template := strings.Replace(string(page), "<!--API_CONTACT-->", link, 1)
	limits := "Servers can accept all suffixes or limit them to a list. The maximum batch size is 20. Servers can lower it and apply per-token quotas."
	if api.Enabled {
		size := api.MaxBatch
		if size == 0 {
			size = developerMaxBatch
		}
		limits = "This server accepts up to " + strconv.Itoa(size) + " domains per request. "
		if allDeveloperSuffixes(api.TLDs) {
			limits += "All suffixes are accepted. "
		} else {
			limits += "Only configured suffixes are accepted. "
		}
		if api.BatchOnly {
			limits += "There are no per-token quotas."
		} else {
			limits += "Per-token request, concurrency and domain limits apply."
		}
	}
	template = strings.Replace(template, "<!--API_LIMITS-->", limits, 1)
	render := func(lang, intro string) []byte {
		markup := `<p class="api-intro" lang="` + htmlLangMap[lang] + `">` + html.EscapeString(intro) + `</p>`
		return []byte(strings.Replace(template, "<!--API_INTRO-->", markup, 1))
	}
	pages := map[string][]byte{"en": render("en", "Try a batch domain check in your browser. No names are sent. All statuses and timestamps are simulated.")}
	for lang, notice := range notices {
		pages[lang] = render(lang, notice)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Explicit locale paths take precedence over the browser preference.
		lang, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if r.URL.Path == "/api.html" {
			lang, _, _ = strings.Cut(strings.ToLower(r.Header.Get("Accept-Language")), ",")
			lang, _, _ = strings.Cut(lang, ";")
			lang, _, _ = strings.Cut(strings.TrimSpace(lang), "-")
			w.Header().Add("Vary", "Accept-Language")
		} else if !supportedLangs[lang] || rest != "api.html" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		body, ok := pages[lang]
		if !ok {
			body = pages["en"]
		}
		w.Write(body)
	})
}
