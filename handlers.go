package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

var validKeyword = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?$`)

func isValidDomainLabel(label string) bool {
	return len(label) > 0 && len(label) <= 63 && validKeyword.MatchString(label)
}

// A suffix may contain multiple labels, for example co.uk or com.au. This
// validates DNS syntax; registry availability is still checked by WHOIS/RDAP.
func isValidDomainSuffix(suffix string) bool {
	if len(suffix) == 0 || len(suffix) > 251 {
		return false
	}
	for _, label := range strings.Split(suffix, ".") {
		if !isValidDomainLabel(label) {
			return false
		}
	}
	return true
}

func isValidDomainName(domain string) bool {
	label, suffix, ok := strings.Cut(domain, ".")
	return ok && len(domain) <= 253 && isValidDomainLabel(label) && isValidDomainSuffix(suffix)
}

func searchTLDs(keyword, raw string) ([]string, error) {
	var tlds []string
	seen := make(map[string]bool)
	for _, suffix := range strings.Split(raw, ",") {
		suffix = normalizeDomain(suffix)
		if suffix == "" {
			continue
		}
		suffix = strings.TrimPrefix(suffix, ".")
		if !isValidDomainSuffix(suffix) || len(keyword)+1+len(suffix) > 253 {
			return nil, fmt.Errorf("invalid TLD: %s", suffix)
		}
		if !seen[suffix] {
			tlds = append(tlds, suffix)
			seen[suffix] = true
		}
	}
	if len(tlds) == 0 {
		return append([]string(nil), DefaultTLDs...), nil
	}
	return tlds, nil
}

type ErrorResponse struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}

func stripSpaces(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c != ' ' && c != '\t' && c != '\u3000' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func handleSearch(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		keyword := normalizeDomain(stripSpaces(r.URL.Query().Get("keyword")))
		if keyword == "" {
			writeError(w, http.StatusBadRequest, "keyword is required")
			return
		}

		hasTLD := strings.Contains(keyword, ".")
		if hasTLD && !isValidDomainName(keyword) {
			writeError(w, http.StatusBadRequest, "invalid domain: use valid labels separated by dots, max 253 chars")
			return
		}
		if !hasTLD && !isValidDomainLabel(keyword) {
			writeError(w, http.StatusBadRequest, "invalid keyword: only letters, digits and hyphens allowed, max 63 chars")
			return
		}

		var tlds []string
		if !hasTLD {
			var err error
			tlds, err = searchTLDs(keyword, r.URL.Query().Get("tlds"))
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}

		stream := r.URL.Query().Get("stream") == "true"

		if stream {
			handleSearchSSE(w, r, rdb, keyword, hasTLD, tlds)
			return
		}

		var results []DomainResult
		if hasTLD {
			result := checkWithCache(r.Context(), rdb, keyword)
			results = []DomainResult{result}
		} else {
			var uncached []string
			cachedMap := make(map[string]DomainResult)
			for _, tld := range tlds {
				domain := keyword + "." + tld
				if cached, ok := getCache(r.Context(), rdb, domain); ok {
					cachedMap[domain] = cached
				} else {
					uncached = append(uncached, tld)
				}
			}
			if len(uncached) > 0 {
				fresh := SearchDomains(keyword, uncached)
				for _, res := range fresh {
					cachedMap[res.Domain] = res
					setCache(r.Context(), rdb, res.Domain, res)
				}
			}
			results = make([]DomainResult, 0, len(tlds))
			for _, tld := range tlds {
				domain := keyword + "." + tld
				if res, ok := cachedMap[domain]; ok {
					results = append(results, res)
				}
			}
		}

		showAvailable := r.URL.Query().Get("available") == "true"
		showRegistered := r.URL.Query().Get("registered") == "true"
		if showAvailable {
			results = filterByStatus(results, "available")
		} else if showRegistered {
			results = filterByStatus(results, "registered")
		}

		for i := range results {
			results[i].RawWhois = ""
		}
		addRegistrationOptionsToResults(results)
		writeJSON(w, http.StatusOK, results)
	}
}

func handleSearchSSE(w http.ResponseWriter, r *http.Request, rdb *redis.Client, keyword string, hasTLD bool, tlds []string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	sendEvent := func(result DomainResult) {
		result.RawWhois = ""
		result = addRegistrationOptions(result)
		data, _ := json.Marshal(result)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	if hasTLD {
		result := checkWithCache(r.Context(), rdb, keyword)
		sendEvent(result)
	} else {
		ch := make(chan DomainResult, len(tlds))
		var wg sync.WaitGroup

		for _, tld := range tlds {
			wg.Add(1)
			go func(t string) {
				defer wg.Done()
				domain := keyword + "." + t
				if cached, ok := getCache(r.Context(), rdb, domain); ok {
					ch <- cached
					return
				}
				result := CheckDomain(domain)
				setCache(r.Context(), rdb, domain, result)
				ch <- result
			}(tld)
		}

		go func() {
			wg.Wait()
			close(ch)
		}()

		for result := range ch {
			sendEvent(result)
		}
	}

	fmt.Fprintf(w, "event: done\ndata: {}\n\n")
	flusher.Flush()
}

func handleWhois(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		domain := normalizeDomain(strings.TrimPrefix(r.URL.Path, "/api/whois/"))

		if !isValidDomainName(domain) {
			writeError(w, http.StatusBadRequest, "invalid domain")
			return
		}

		if r.URL.Query().Get("preview") == "true" {
			if cached, ok := getCache(r.Context(), rdb, domain); ok {
				cached = addRegistrationOptions(cached)
				writeJSON(w, http.StatusOK, cached)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		result := CheckDomain(domain)
		setCache(r.Context(), rdb, domain, result)
		result = addRegistrationOptions(result)
		writeJSON(w, http.StatusOK, result)
	}
}

func checkWithCache(ctx context.Context, rdb *redis.Client, domain string) DomainResult {
	domain = normalizeDomain(domain)
	if cached, ok := getCache(ctx, rdb, domain); ok {
		return cached
	}
	result := CheckDomain(domain)
	setCache(ctx, rdb, domain, result)
	return result
}

func getCache(ctx context.Context, rdb *redis.Client, domain string) (DomainResult, bool) {
	if rdb == nil {
		return DomainResult{}, false
	}
	val, err := rdb.Get(ctx, cacheKey(domain)).Result()
	if err != nil {
		return DomainResult{}, false
	}
	var result DomainResult
	if err := json.Unmarshal([]byte(val), &result); err != nil {
		return DomainResult{}, false
	}
	return result, true
}

func setCache(ctx context.Context, rdb *redis.Client, domain string, result DomainResult) {
	if rdb == nil {
		return
	}
	ttl, ok := cacheTTL(result, time.Now())
	if !ok {
		return
	}
	lite := DomainResult{
		Domain:     result.Domain,
		Status:     result.Status,
		Registered: result.Registered,
		Expires:    result.Expires,
	}
	data, err := json.Marshal(lite)
	if err != nil {
		return
	}
	if err := rdb.Set(ctx, cacheKey(domain), data, ttl).Err(); err != nil {
		log.Printf("redis SET error for %s: %v", domain, err)
	}
}

func cacheKey(domain string) string {
	return "dq:" + normalizeDomain(domain)
}

func normalizeDomain(domain string) string {
	return strings.ToLower(strings.TrimSpace(domain))
}

func cacheTTL(result DomainResult, now time.Time) (time.Duration, bool) {
	switch result.Status {
	case "available":
		if AppConfig.AvailableCacheTTL <= 0 {
			return 0, false
		}
		return AppConfig.AvailableCacheTTL, true
	case "reserved":
		if AppConfig.RegisteredCacheTTL <= 0 {
			return 0, false
		}
		return AppConfig.RegisteredCacheTTL, true
	case "registered":
		if AppConfig.RegisteredCacheTTL <= 0 {
			return 0, false
		}
		ttl := AppConfig.RegisteredCacheTTL
		if result.Expires == "" {
			if ttl > 24*time.Hour {
				ttl = 24 * time.Hour
			}
			return ttl, true
		}
		expiresAt, err := time.Parse(time.RFC3339, result.Expires)
		if err != nil {
			if ttl > 24*time.Hour {
				ttl = 24 * time.Hour
			}
			return ttl, true
		}
		untilRefresh := expiresAt.Sub(now) - 24*time.Hour
		if untilRefresh <= 0 {
			return time.Hour, true
		}
		if untilRefresh < ttl {
			ttl = untilRefresh
		}
		if ttl < time.Hour {
			ttl = time.Hour
		}
		return ttl, true
	default:
		return 0, false
	}
}

func filterByStatus(results []DomainResult, status string) []DomainResult {
	filtered := make([]DomainResult, 0, len(results))
	for _, r := range results {
		if r.Status == status {
			filtered = append(filtered, r)
		}
	}
	return filtered
}
