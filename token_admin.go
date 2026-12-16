package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"
)

const (
	adminSessionTTL  = 30 * time.Minute
	maxAdminSessions = 32
	maxAdminLoginIPs = 512
	adminLoginBurst  = 5
)

type adminSession struct {
	csrf    string
	expires time.Time
}

type tokenAdmin struct {
	keyDigest []byte
	store     *tokenStore

	mu          sync.Mutex
	sessions    map[string]adminSession
	failures    map[string]*rate.Limiter
	nextCleanup time.Time
}

func newTokenAdmin(adminKeySHA256 string, store *tokenStore) http.Handler {
	digest, err := hex.DecodeString(adminKeySHA256)
	if err != nil || len(digest) != sha256.Size || store == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			writeError(w, http.StatusNotFound, "not_found")
		})
	}
	return &tokenAdmin{
		keyDigest: digest,
		store:     store,
		sessions:  make(map[string]adminSession),
		failures:  make(map[string]*rate.Limiter),
	}
}

// Only the local Nginx proxy in deploy/dmcheck.nginx is trusted to set
// forwarded headers. Plain HTTP is for a browser on the same machine only.
func adminTransport(r *http.Request) (scheme, ip string) {
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	if r.TLS != nil {
		return "https", peer
	}
	if !net.ParseIP(peer).IsLoopback() {
		return "", ""
	}
	switch r.Header.Get("X-Forwarded-Proto") {
	case "https":
		if client := net.ParseIP(r.Header.Get("X-Real-IP")); client != nil {
			return "https", client.String()
		}
		return "https", peer
	case "":
		host := (&url.URL{Host: r.Host}).Hostname()
		if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
			return "http", peer
		}
	}
	return "", ""
}

func (a *tokenAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scheme, ip := adminTransport(r)
	if scheme == "" {
		writeError(w, http.StatusForbidden, "https_required")
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		writeError(w, http.StatusForbidden, "origin_invalid")
		return
	}
	origins := r.Header.Values("Origin")
	if r.Method == http.MethodPost || len(origins) != 0 {
		if len(origins) != 1 || !strings.EqualFold(origins[0], scheme+"://"+r.Host) {
			writeError(w, http.StatusForbidden, "origin_invalid")
			return
		}
	}

	cookie := http.Cookie{
		Name: "__Host-dmcheck-admin", Path: "/", Secure: true, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(adminSessionTTL.Seconds()),
	}
	if scheme == "http" {
		cookie.Name, cookie.Path, cookie.Secure = "dmcheck-admin-local", "/admin/api/", false
	}
	if current, err := r.Cookie(cookie.Name); err == nil {
		cookie.Value = current.Value
	}

	path := r.URL.Path
	if path == "/admin/api/login" {
		if adminMethod(w, r, http.MethodPost) {
			a.login(w, r, ip, cookie)
		}
		return
	}
	a.mu.Lock()
	session := a.sessions[cookie.Value]
	a.mu.Unlock()
	if !time.Now().Before(session.expires) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if r.Method == http.MethodPost && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(session.csrf)) != 1 {
		writeError(w, http.StatusForbidden, "csrf_invalid")
		return
	}
	switch {
	case path == "/admin/api/session":
		if adminMethod(w, r, http.MethodGet) {
			session.respond(w)
		}
	case path == "/admin/api/logout":
		if !adminMethod(w, r, http.MethodPost) || adminBody(w, r) == nil {
			return
		}
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
		cookie.Value, cookie.MaxAge = "", -1
		http.SetCookie(w, &cookie)
		w.WriteHeader(http.StatusNoContent)
	case path == "/admin/api/tokens":
		if r.Method == http.MethodPost {
			a.create(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET, POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		rows, err := a.store.list(r.Context())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "storage_unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tokens": rows})
	case strings.HasPrefix(path, "/admin/api/tokens/") && strings.HasSuffix(path, "/revoke"):
		if !adminMethod(w, r, http.MethodPost) || adminBody(w, r) == nil {
			return
		}
		rawID := strings.TrimSuffix(strings.TrimPrefix(path, "/admin/api/tokens/"), "/revoke")
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != rawID {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		revoked, err := a.store.revoke(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "storage_unavailable")
		} else if !revoked {
			writeError(w, http.StatusNotFound, "not_found")
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		writeError(w, http.StatusNotFound, "not_found")
	}
}

func adminMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	return false
}

// The admin protocol only accepts a small JSON object of string fields.
// Reject duplicates, unknown keys, trailing data and null (including on logout).
func adminBody(w http.ResponseWriter, r *http.Request, fields ...string) map[string]string {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "invalid_request")
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	obj := make(map[string]string)
	start, err := dec.Token()
	if err == nil && start == json.Delim('{') {
		for dec.More() {
			name, _ := dec.Token()
			key, ok := name.(string)
			if _, exists := obj[key]; !ok || exists || !slices.Contains(fields, key) {
				writeError(w, http.StatusBadRequest, "invalid_request")
				return nil
			}
			next, err := dec.Token()
			value, isString := next.(string)
			if err != nil || !isString {
				writeError(w, http.StatusBadRequest, "invalid_request")
				return nil
			}
			obj[key] = value
		}
		if end, err := dec.Token(); err == nil && end == json.Delim('}') && dec.Decode(new(any)) == io.EOF {
			return obj
		}
	}
	writeError(w, http.StatusBadRequest, "invalid_request")
	return nil
}

func (a *tokenAdmin) login(w http.ResponseWriter, r *http.Request, ip string, cookie http.Cookie) {
	body := adminBody(w, r, "key")
	if body == nil {
		return
	}
	digest := sha256.Sum256([]byte(body["key"]))
	valid := subtle.ConstantTimeCompare(digest[:], a.keyDigest) == 1 && body["key"] != ""
	if !a.allowLogin(ip, valid) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}
	if !valid {
		writeError(w, http.StatusUnauthorized, "admin_key_invalid")
		return
	}
	session := adminSession{csrf: rand.Text(), expires: time.Now().Add(adminSessionTTL)}
	a.mu.Lock()
	delete(a.sessions, cookie.Value)
	if len(a.sessions) >= maxAdminSessions {
		oldest := ""
		for id, s := range a.sessions {
			if oldest == "" || s.expires.Before(a.sessions[oldest].expires) {
				oldest = id
			}
		}
		delete(a.sessions, oldest)
	}
	cookie.Value = rand.Text()
	a.sessions[cookie.Value] = session
	a.mu.Unlock()
	http.SetCookie(w, &cookie)
	session.respond(w)
}

func (s adminSession) respond(w http.ResponseWriter) {
	remaining := time.Until(s.expires)
	writeJSON(w, http.StatusOK, map[string]any{
		"csrf":       s.csrf,
		"expires_in": max(0, (remaining+time.Second-1)/time.Second),
	})
}

// Recover one attempt per minute. At capacity, new clients share a bucket
// until an idle address can be dropped without resetting its rate limit.
func (a *tokenAdmin) allowLogin(ip string, valid bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if !now.Before(a.nextCleanup) {
		for addr, bucket := range a.failures {
			if bucket.TokensAt(now) >= adminLoginBurst {
				delete(a.failures, addr)
			}
		}
		a.nextCleanup = now.Add(time.Minute)
	}
	if len(a.failures) >= maxAdminLoginIPs && a.failures[ip] == nil {
		ip = ""
	}
	bucket := a.failures[ip]
	if bucket == nil {
		bucket = rate.NewLimiter(rate.Every(time.Minute), adminLoginBurst)
		a.failures[ip] = bucket
	}
	if !bucket.AllowN(now, 1) {
		return false
	}
	if valid {
		delete(a.failures, ip)
	}
	return true
}

func (a *tokenAdmin) create(w http.ResponseWriter, r *http.Request) {
	body := adminBody(w, r, "note", "request_id")
	if body == nil {
		return
	}
	note := strings.TrimSpace(body["note"])
	if note == "" || utf8.RuneCountInString(note) > 80 || strings.IndexFunc(note, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "invalid_note")
		return
	}
	id := body["request_id"]
	if decoded, err := hex.DecodeString(id); err != nil || len(decoded) != 16 {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	record, secret, err := a.store.create(r.Context(), note, strings.ToLower(id))
	if errors.Is(err, errDuplicateIssue) {
		writeError(w, http.StatusConflict, "duplicate_issue")
	} else if err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable")
	} else {
		writeJSON(w, http.StatusCreated, map[string]any{"token": secret, "record": record})
	}
}
