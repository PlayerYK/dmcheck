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

const (
	maxSearchTLDs    = 100
	webLookupTimeout = 60 * time.Second
)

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
	for suffix := range strings.SplitSeq(raw, ",") {
		suffix = normalizeDomain(suffix)
		if suffix == "" {
			continue
		}
		suffix = strings.TrimPrefix(suffix, ".")
		if !isValidDomainSuffix(suffix) || len(keyword)+1+len(suffix) > 253 {
			return nil, fmt.Errorf("invalid TLD: %s", suffix)
		}
		if !seen[suffix] {
			if len(tlds) >= maxSearchTLDs {
				return nil, fmt.Errorf("too many TLDs: maximum %d", maxSearchTLDs)
			}
			tlds = append(tlds, suffix)
			seen[suffix] = true
		}
	}
	if len(tlds) == 0 {
		if len(DefaultTLDs) > maxSearchTLDs {
			return nil, fmt.Errorf("too many TLDs: maximum %d", maxSearchTLDs)
		}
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
	return defaultResolver.handleSearch(rdb)
}

func (resolver *domainResolver) handleSearch(rdb *redis.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		q := r.URL.Query()
		keyword := normalizeDomain(stripSpaces(q.Get("keyword")))
		if keyword == "" {
			writeError(w, http.StatusBadRequest, "keyword is required")
			return
		}

		domains := []string{keyword}
		var priority string
		if strings.Contains(keyword, ".") {
			if !isValidDomainName(keyword) {
				writeError(w, http.StatusBadRequest, "invalid domain: use valid labels separated by dots, max 253 chars")
				return
			}
		} else {
			if !isValidDomainLabel(keyword) {
				writeError(w, http.StatusBadRequest, "invalid keyword: only letters, digits and hyphens allowed, max 63 chars")
				return
			}
			tlds, err := searchTLDs(keyword, q.Get("tlds"))
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			domains = make([]string, len(tlds))
			for i, tld := range tlds {
				domains[i] = keyword + "." + tld
			}
			priority = keyword + "." + strings.TrimPrefix(normalizeDomain(q.Get("priority")), ".")
		}

		summary := q.Get("mode") == "summary"
		stream := q.Get("stream") == "true"
		var results []DomainResult
		var flusher http.Flusher
		if stream {
			var ok bool
			flusher, ok = w.(http.Flusher)
			if !ok {
				writeError(w, http.StatusInternalServerError, "streaming not supported")
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Accel-Buffering", "no")
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else {
			results = make([]DomainResult, len(domains))
		}

		started := false
		emit := func(index int, result DomainResult) error {
			if summary {
				result = result.summary()
			} else {
				result.RawWhois = ""
			}
			if !stream {
				results[index] = result
				return nil
			}
			data, err := json.Marshal(addRegistrationOptions(result))
			if err != nil {
				return err
			}
			started = true
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return err
			}
			flusher.Flush()
			return nil
		}

		ctx, cancel := context.WithTimeout(r.Context(), webLookupTimeout)
		defer cancel()
		if !resolver.search(ctx, rdb, domains, priority, summary, emit) {
			// An open stream must end without a done event so that the
			// browser keeps completed rows and can retry only missing ones.
			if !started && ctx.Err() == context.DeadlineExceeded {
				writeError(w, http.StatusGatewayTimeout, "lookup timeout")
			}
			return
		}
		if stream {
			fmt.Fprint(w, "event: done\ndata: {}\n\n")
			flusher.Flush()
			return
		}

		if q.Get("available") == "true" {
			results = filterByStatus(results, "available")
		} else if q.Get("registered") == "true" {
			results = filterByStatus(results, "registered")
		}
		addRegistrationOptionsToResults(results)
		writeJSON(w, http.StatusOK, results)
	}
}

// Bound work per request, including large custom lists. One default set plus
// an explicit suffix can be in flight without waiting for another result.
const maxBatchLookups = 16

func (resolver *domainResolver) search(ctx context.Context, rdb *redis.Client, domains []string, priority string, summary bool, emit func(int, DomainResult) error) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Read the whole set in one round trip. Priority only reorders a member
	// of this batch, never introduces a new domain or changes JSON order.
	cached := loadResultsForMode(ctx, rdb, domains, summary)
	misses := make([]int, 0, len(domains))
	for i, domain := range domains {
		if hit, ok := cached.hits[domain]; ok {
			if ctx.Err() != nil || emit(i, hit) != nil {
				return false
			}
			continue
		}
		misses = append(misses, i)
		if domain == priority {
			copy(misses[1:], misses[:len(misses)-1])
			misses[0] = i
		}
	}

	type answer struct {
		index  int
		result DomainResult
	}
	answers := make(chan answer, maxBatchLookups)
	var writes sync.WaitGroup
	defer writes.Wait()
	active := 0
	for len(misses) > 0 || active > 0 {
		for active < maxBatchLookups && len(misses) > 0 && ctx.Err() == nil {
			i := misses[0]
			misses = misses[1:]
			active++
			call := resolver.start(lookupKey{domains[i], summary})
			go func() {
				if result, ok := resolver.wait(ctx, call); ok {
					answers <- answer{i, result}
				}
			}()
		}
		select {
		case <-ctx.Done():
			return false
		case a := <-answers:
			active--
			if ctx.Err() != nil || emit(a.index, a.result) != nil {
				cancel()
				return false
			}
			// A slow cache must not delay a ready event. Skip cache writes
			// under pressure instead of building an unbounded queue.
			if cached.rdb != nil {
				select {
				case cacheWriters <- struct{}{}:
					writes.Go(func() {
						defer func() { <-cacheWriters }()
						cached.store(ctx, a.result, summary)
					})
				default:
				}
			}
		}
	}
	return ctx.Err() == nil
}

func handleWhois(rdb *redis.Client) http.HandlerFunc {
	return defaultResolver.handleWhois(rdb)
}

func (resolver *domainResolver) handleWhois(rdb *redis.Client) http.HandlerFunc {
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
			if cached, ok := readCache(r.Context(), rdb, []string{domain})[domain]; ok {
				writeJSON(w, http.StatusOK, addRegistrationOptions(cached))
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if r.Context().Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), webLookupTimeout)
		defer cancel()
		call := resolver.start(lookupKey{domain: domain})
		if result, ok := resolver.wait(ctx, call); ok {
			if rdb != nil && result.Status == "available" && AppConfig.AvailableCacheTTL <= 0 {
				// Live details can contradict a cached registration. Expire
				// that entry without caching the available result.
				ctx, cancel := context.WithTimeout(r.Context(), cacheTimeout)
				defer cancel()
				if err := rdb.Del(ctx, cacheKey(domain)).Err(); err != nil && ctx.Err() == nil {
					log.Printf("redis cache invalidation failed: %v", err)
				}
			} else {
				setCache(r.Context(), rdb, result, false)
			}
			writeJSON(w, http.StatusOK, addRegistrationOptions(result))
		} else if ctx.Err() == context.DeadlineExceeded {
			writeError(w, http.StatusGatewayTimeout, "lookup timeout")
		}
	}
}

const cacheTimeout = 150 * time.Millisecond

var cacheWriters = make(chan struct{}, maxBatchLookups)

// Keep the old bytes of entries requiring a refresh only for this batch.
// A live result can then repair or invalidate a key without racing newer writes.
type resultCache struct {
	rdb   *redis.Client
	hits  map[string]DomainResult
	stale map[string]string
}

func readCache(ctx context.Context, rdb *redis.Client, domains []string) map[string]DomainResult {
	return loadResults(ctx, rdb, domains).hits
}

func loadResults(ctx context.Context, rdb *redis.Client, domains []string) resultCache {
	return loadResultsForMode(ctx, rdb, domains, true)
}

func loadResultsForMode(ctx context.Context, rdb *redis.Client, domains []string, summary bool) resultCache {
	if rdb == nil || len(domains) == 0 {
		return resultCache{}
	}
	keys := make([]string, len(domains))
	for i, domain := range domains {
		keys[i] = cacheKey(domain)
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	values, err := rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return resultCache{}
	}
	cache := resultCache{rdb: rdb, hits: make(map[string]DomainResult)}
	now := time.Now()
	for i, value := range values {
		raw, ok := value.(string)
		if !ok {
			continue
		}
		var result DomainResult
		if json.Unmarshal([]byte(raw), &result) != nil || result.Domain != domains[i] {
			continue
		}
		// Redis stores summaries only. A full search needs live registrar
		// and nameserver data even when a registration summary is fresh.
		refresh := !summary && result.Status == "registered"
		if _, ok := cacheTTL(result, now); ok && !refresh {
			cache.hits[result.Domain] = result
		} else if refresh || !validCheckTime(result.CheckedAt, now) {
			if cache.stale == nil {
				cache.stale = make(map[string]string)
			}
			cache.stale[result.Domain] = raw
		}
	}
	return cache
}

func setCache(ctx context.Context, rdb *redis.Client, result DomainResult, summary bool) {
	resultCache{rdb: rdb}.store(ctx, result, summary)
}

func (cache resultCache) store(ctx context.Context, result DomainResult, summary bool) {
	if cache.rdb == nil {
		return
	}
	now := time.Now()
	ttl, save := cacheTTL(result, now)
	old, stale := cache.stale[result.Domain]
	if !save && !(stale && result.Status == "available" && validCheckTime(result.CheckedAt, now)) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	key := cacheKey(result.Domain)
	var err error
	if !save {
		// An available result is not stored by default. Remove only the
		// exact entry that this live result contradicts.
		err = cache.rdb.Eval(ctx, `
			if redis.call('GET', KEYS[1]) == ARGV[1] then
				return redis.call('DEL', KEYS[1])
			end
			return 0`, []string{key}, old).Err()
	} else {
		data, marshalErr := json.Marshal(result.summary())
		if marshalErr != nil {
			return
		}
		switch {
		case stale:
			err = cache.rdb.Eval(ctx, `
				local current = redis.call('GET', KEYS[1])
				if not current or current == ARGV[1] then
					return redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
				end
				return 0`, []string{key}, old, data, max(ttl.Milliseconds(), 1)).Err()
		case summary:
			err = cache.rdb.SetNX(ctx, key, data, ttl).Err()
		default:
			err = cache.rdb.Set(ctx, key, data, ttl).Err()
		}
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("redis cache write failed: %v", err)
	}
}

func cacheKey(domain string) string {
	return "dq:" + normalizeDomain(domain)
}

func normalizeDomain(domain string) string {
	return strings.ToLower(strings.TrimSpace(domain))
}

// Legacy entries predate both checked_at and stricter WHOIS parsing.
func validCheckTime(stamp string, now time.Time) bool {
	checked, err := time.Parse(time.RFC3339, stamp)
	return err == nil && !checked.IsZero() && !checked.After(now)
}

func cacheTTL(result DomainResult, now time.Time) (time.Duration, bool) {
	if !validCheckTime(result.CheckedAt, now) {
		return 0, false
	}
	switch result.Status {
	case "available":
		if AppConfig.AvailableCacheTTL <= 0 {
			return 0, false
		}
		return AppConfig.AvailableCacheTTL, true
	case "registered", "reserved":
		ttl := AppConfig.RegisteredCacheTTL
		// go-redis rounds positive sub-millisecond TTLs up to one millisecond.
		if ttl < time.Millisecond {
			return 0, false
		}
		if result.Status == "reserved" {
			return ttl, true
		}
		if result.Expires == "" {
			return min(ttl, 24*time.Hour), true
		}
		expiresAt, err := time.Parse(time.RFC3339, result.Expires)
		if err != nil {
			return min(ttl, 24*time.Hour), true
		}
		untilRefresh := expiresAt.Add(-24 * time.Hour).Sub(now)
		return min(ttl, max(time.Hour, untilRefresh)), true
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
