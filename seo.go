package main

import (
	"bytes"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Paths are appended to this base, so a query or fragment would hide part
// of the resulting URL. Never expose credentials in public metadata.
func configuredSiteURL() *url.URL {
	raw := strings.TrimRight(strings.TrimSpace(AppConfig.SiteURL), "/")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(raw, `?#\"<>`) || strings.HasSuffix(u.Host, ":") {
		return nil
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil
		}
	}
	return u
}

func siteBaseURL() string {
	if u := configuredSiteURL(); u != nil {
		return u.String()
	}
	return defaultRuntimeConfig().SiteURL
}

// Keep the embedded files usable with the default site. Render overrides
// once, after which all locale aliases can serve the same content.
func siteFileServer(sfs fs.FS) http.Handler {
	files := http.FileServer(http.FS(sfs))
	base := siteBaseURL()
	defaultBase := defaultRuntimeConfig().SiteURL
	if base == defaultBase {
		return files
	}

	pages := make(map[string][]byte)
	for _, name := range []string{"robots.txt", "sitemap.xml", "privacy.html", "tos.html"} {
		data, err := fs.ReadFile(sfs, name)
		if err != nil {
			panic(err)
		}
		replacement := escapeHTML(base)
		if name == "robots.txt" {
			replacement = base
		}
		pages["/"+name] = bytes.ReplaceAll(data, []byte(defaultBase+"/"), []byte(replacement+"/"))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if data, ok := pages[r.URL.Path]; ok {
			http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(data))
			return
		}
		files.ServeHTTP(w, r)
	})
}
