package main

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

var supportedLangs = map[string]bool{
	"zh": true, "ja": true, "ko": true, "es": true,
}

//go:embed static/*
var staticFiles embed.FS

func main() {
	loadConfig()

	rdb := cacheClient(AppConfig)
	if rdb != nil {
		defer rdb.Close()
	}

	store := configuredTokenStore(AppConfig.DeveloperAPI)
	if store != nil {
		defer store.Close()
	}
	limiter := NewRateLimiter(AppConfig.RateLimit, AppConfig.RateBurst)

	srv := &http.Server{
		Addr:         ":" + AppConfig.Port,
		Handler:      newHandler(rdb, limiter, store),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("dmcheck service listening on :%s", AppConfig.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-sigCtx.Done()
	log.Println("shutting down...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
	log.Println("server stopped")
}

func cacheClient(cfg runtimeConfig) *redis.Client {
	if cfg.RedisAddr == "" {
		return nil
	}
	// Preserve the cheap no-Redis path for default installations. When
	// previews depend on Redis, keep the client even if Redis starts later.
	// A failed MGET pauses external previews until a read succeeds again.
	if len(cfg.InstantTLDs) == 0 {
		conn, err := net.DialTimeout("tcp", cfg.RedisAddr, 2*time.Second)
		if err != nil {
			log.Printf("Redis not available at %s, running without cache", cfg.RedisAddr)
			return nil
		}
		conn.Close()
	}
	return redis.NewClient(&redis.Options{
		Addr:                  cfg.RedisAddr,
		ContextTimeoutEnabled: true,
		DialTimeout:           cacheTimeout,
		DialerRetries:         1,
		MaxRetries:            -1,
	})
}

func newHandler(rdb *redis.Client, limiter *RateLimiter, store *tokenStore) http.Handler {
	mux := http.NewServeMux()
	// Keep capacity for details and submitted searches even during a burst
	// of previews. The developer API has its own admission policy.
	mux.Handle("/api/search", limitConcurrent(4, handleSearch(rdb)))
	mux.Handle("/api/whois/", limitConcurrent(8, handleWhois(rdb)))
	if mode := AppConfig.instantMode(); mode == "cache" || mode == "live" {
		preview := defaultResolver.handlePreview(rdb, limiter, AppConfig.InstantTLDs, AppConfig.InstantLive)
		mux.Handle("/api/preview", http.NewCrossOriginProtection().Handler(limitConcurrent(8, preview)))
	}
	contact := ""
	if api := AppConfig.DeveloperAPI; api.enabled() && store != nil {
		mux.Handle(developerAPIPath, http.NewCrossOriginProtection().Handler(defaultResolver.handleDeveloperAPI(api, store)))
		mux.Handle("/admin/", adminRoutes(api.AdminKeySHA256, store))
		if !api.PrivateBeta {
			contact = api.Contact
		}
	}

	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		log.Fatal(err)
	}
	notices := buildLangPages(staticFS)
	fileServer := http.FileServer(http.FS(staticFS))
	mux.Handle("/", playgroundMiddleware(langMiddleware(fileServer), contact, notices))

	return canonicalHostMiddleware(limiter.Middleware(corsMiddleware(mux)))
}

func canonicalHostMiddleware(next http.Handler) http.Handler {
	canonical, err := url.Parse(AppConfig.SiteURL)
	if err != nil || (canonical.Scheme != "https" && canonical.Scheme != "http") || canonical.Hostname() == "" || canonical.User != nil {
		return next
	}
	canonicalHostname := strings.ToLower(strings.TrimSuffix(canonical.Hostname(), "."))
	if strings.HasPrefix(canonicalHostname, "www.") {
		return next
	}
	alias := "www." + canonicalHostname

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostname := r.Host
		if host, _, err := net.SplitHostPort(hostname); err == nil {
			hostname = host
		}
		if !strings.EqualFold(strings.TrimSuffix(hostname, "."), alias) {
			next.ServeHTTP(w, r)
			return
		}

		// Build from the configured origin, never from Host or forwarded headers.
		// Keep escaped paths and query values intact when consolidating the alias.
		target := *canonical
		target.Path = r.URL.Path
		target.RawPath = r.URL.RawPath
		target.RawQuery = r.URL.RawQuery
		target.ForceQuery = r.URL.ForceQuery
		target.Fragment = ""
		http.Redirect(w, r, target.String(), http.StatusMovedPermanently)
	})
}

func langMiddleware(fileServer http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")

		if path == "" || path == "index.html" {
			serveLangPage(w, "en")
			return
		}
		if path == "faq.html" {
			serveFAQPage(w, "en")
			return
		}

		parts := strings.SplitN(path, "/", 2)
		if len(parts) >= 1 && supportedLangs[parts[0]] {
			rest := ""
			if len(parts) > 1 {
				rest = parts[1]
			}
			if rest == "" || rest == "index.html" {
				serveLangPage(w, parts[0])
				return
			}
			if rest == "faq.html" {
				serveFAQPage(w, parts[0])
				return
			}
			r.URL.Path = "/" + rest
		}
		fileServer.ServeHTTP(w, r)
	})
}

func serveLangPage(w http.ResponseWriter, lang string) {
	page, ok := langPages[lang]
	if !ok {
		page = langPages["en"]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}

func serveFAQPage(w http.ResponseWriter, lang string) {
	page, ok := faqPages[lang]
	if !ok {
		page = faqPages["en"]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/admin/") || r.URL.Path == "/api/preview" || strings.HasPrefix(r.URL.Path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
