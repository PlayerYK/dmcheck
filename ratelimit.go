package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Admit requests before reading a body or starting a stream. Do not queue
// excess callers or wrap the ResponseWriter (SSE requires http.Flusher).
func limitConcurrent(limit int, next http.Handler) http.Handler {
	slots := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusServiceUnavailable, "busy")
		}
	})
}

const maxTrackedVisitors = 4096

type visitor struct {
	limiter         *rate.Limiter
	previewRequests *rate.Limiter
	previewDomains  *rate.Limiter
	lastSeen        time.Time
}

type RateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	r        rate.Limit
	burst    int
}

func NewRateLimiter(r rate.Limit, burst int) *RateLimiter {
	rl := &RateLimiter{
		visitors: make(map[string]*visitor),
		r:        r,
		burst:    burst,
	}
	go rl.cleanup()
	return rl
}

func (rl *RateLimiter) getVisitor(ip string) *visitor {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Bound memory across IP churn. New visitors share a bucket until
	// cleanup frees space. Keep existing visitors' budgets intact.
	if len(rl.visitors) >= maxTrackedVisitors && rl.visitors[ip] == nil {
		ip = ""
	}
	v := rl.visitors[ip]
	if v == nil {
		v = &visitor{
			limiter:         rate.NewLimiter(rl.r, rl.burst),
			previewRequests: rate.NewLimiter(1, 2),
			previewDomains:  rate.NewLimiter(18.0/60, 6),
		}
		rl.visitors[ip] = v
	}
	v.lastSeen = time.Now()
	return v
}

func (rl *RateLimiter) cleanup() {
	for {
		time.Sleep(3 * time.Minute)
		rl.mu.Lock()
		for ip, v := range rl.visitors {
			if time.Since(v.lastSeen) > 3*time.Minute {
				delete(rl.visitors, ip)
			}
		}
		rl.mu.Unlock()
	}
}

func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The developer endpoint enforces its own admission policy.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != developerAPIPath {
			v := rl.getVisitor(extractIP(r))
			if r.URL.Path == "/api/preview" {
				if !v.previewRequests.Allow() {
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("Retry-After", "1")
					writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
					return
				}
			} else if !v.limiter.Allow() {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func extractIP(r *http.Request) string {
	// Do not retain arbitrary proxy header strings as map keys.
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
		return ip.String()
	}
	first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ",")
	if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
		return ip.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
