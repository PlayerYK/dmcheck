package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	developerAPIPath      = "/api/v1/check"
	developerMaxBatch     = 20
	developerMaxPerMin    = 60
	developerBatchTimeout = 8 * time.Second
)

type developerAPIConfig struct {
	TLDs             []string
	Enabled          bool
	BatchOnly        bool
	PrivateBeta      bool
	AdminKeySHA256   string
	Contact          string
	DBPath           string
	DomainsPerMinute int
	MaxBatch         int
}

func allDeveloperSuffixes(allowed []string) bool {
	return len(allowed) == 1 && allowed[0] == "*"
}

func (cfg developerAPIConfig) enabled() bool {
	if !cfg.Enabled || len(cfg.TLDs) == 0 || cfg.MaxBatch < 0 || cfg.MaxBatch > developerMaxBatch ||
		cfg.DomainsPerMinute < 0 || cfg.DomainsPerMinute > developerMaxPerMin {
		return false
	}
	for _, suffix := range cfg.TLDs {
		if !allDeveloperSuffixes(cfg.TLDs) && !isValidDomainSuffix(suffix) {
			return false
		}
	}
	if len(cfg.AdminKeySHA256) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(cfg.AdminKeySHA256)
	return err == nil
}

func developerBearer(req *http.Request) string {
	values := req.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, _ := strings.Cut(values[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || strings.ContainsAny(token, " \t,\r\n") {
		return ""
	}
	return token
}

type developerResult struct {
	Index     int    `json:"index"`
	Domain    string `json:"domain"`
	Status    string `json:"status"`
	CheckedAt string `json:"checked_at,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Accept exactly one "domains" key. A second key (including a duplicate)
// must not replace a previously validated batch. A JSON null is not a name.
func developerInput(body []byte, limit int) []*string {
	dec := json.NewDecoder(bytes.NewReader(body))
	open, _ := dec.Token()
	key, _ := dec.Token()
	var names []*string
	if open != json.Delim('{') || key != "domains" || dec.Decode(&names) != nil ||
		len(names) == 0 || len(names) > limit || slices.Contains(names, nil) {
		return nil
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil
	}
	return names
}

func developerRows(names []*string, allowed []string) ([]developerResult, []int, map[int]int) {
	rows := make([]developerResult, len(names))
	first := make(map[string]int)
	duplicates := make(map[int]int)
	var work []int
	for i, name := range names {
		domain := strings.TrimSuffix(strings.TrimSpace(*name), ".")
		rows[i] = developerResult{Index: i, Domain: domain, Status: "unknown"}
		// Validate ASCII before case folding to avoid mapping a Unicode
		// label (e.g. a Kelvin sign) to an unrelated ASCII name.
		if !isValidDomainName(domain) {
			rows[i].Error = "invalid_domain"
			continue
		}
		domain = strings.ToLower(domain)
		rows[i].Domain = domain
		_, suffix, _ := strings.Cut(domain, ".")
		if !allDeveloperSuffixes(allowed) && !slices.Contains(allowed, suffix) {
			rows[i].Error = "unsupported_suffix"
			continue
		}
		if original, ok := first[domain]; ok {
			duplicates[i] = original
			continue
		}
		first[domain] = i
		work = append(work, i)
	}
	return rows, work, duplicates
}

type developerCredentials interface {
	authenticate(context.Context, string) (int64, error)
	touch(context.Context, int64) error
}

func (r *domainResolver) handleDeveloperAPI(cfg developerAPIConfig, store *tokenStore, rdb *redis.Client) http.HandlerFunc {
	if store == nil {
		return http.NotFound
	}
	return r.developerHandler(cfg, store, rdb)
}

func developerReject(w http.ResponseWriter, status, retry int) {
	switch status {
	case http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, status, "unauthorized")
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, status, "rate_limited")
	default:
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, http.StatusServiceUnavailable, "busy")
	}
}

func (r *domainResolver) developerHandler(cfg developerAPIConfig, store developerCredentials, rdb *redis.Client) http.HandlerFunc {
	if !cfg.enabled() {
		return http.NotFound
	}
	if cfg.MaxBatch == 0 {
		cfg.MaxBatch = developerMaxBatch
	}
	if !cfg.BatchOnly && cfg.DomainsPerMinute == 0 {
		cfg.DomainsPerMinute = developerMaxPerMin
	}
	limits := &developerLimits{budgets: make(map[int64]*developerBudget)}
	check := func(ctx context.Context, id int64, budget *developerBudget, rows []developerResult, work []int) (int, int) {
		// Check only normalized, authorized names. Cached results keep their
		// original timestamp and never consume a registry slot or domain quota.
		var cached resultCache
		if rdb != nil && len(work) != 0 {
			domains := make([]string, len(work))
			for j, i := range work {
				domains[j] = rows[i].Domain
			}
			cached = loadResults(ctx, rdb, domains)
			work = slices.DeleteFunc(work, func(i int) bool {
				hit, ok := cached.hits[rows[i].Domain]
				if ok {
					rows[i].Status, rows[i].CheckedAt = hit.Status, hit.CheckedAt
				}
				return ok
			})
		}
		var batch *developerBatch
		if len(work) > 0 {
			var status, retry int
			batch, status, retry = limits.admit(budget, len(work), r.manualBusy())
			if batch == nil {
				return status, retry
			}
			defer batch.finish()
		}
		// This conditional write rechecks revocation after reading the body.
		// Malformed, throttled or refused requests never update last use.
		if err := store.touch(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return http.StatusUnauthorized, 0
		} else if err != nil {
			return http.StatusServiceUnavailable, 5
		}
		if batch != nil {
			ctx, cancel := context.WithTimeout(ctx, developerBatchTimeout)
			defer cancel()
			r.runDeveloperBatch(ctx, batch, rows, work, cached)
		}
		return http.StatusOK, 0
	}

	// Bound HTTP and database work even for invalid credentials. Slow
	// uploads and writes never hold a registry batch slot.
	return limitConcurrent(32, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if req.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		secret := developerBearer(req)
		if secret == "" {
			developerReject(w, http.StatusUnauthorized, 0)
			return
		}
		id, err := store.authenticate(req.Context(), secret)
		if err != nil {
			developerReject(w, http.StatusServiceUnavailable, 5)
			return
		}
		if id <= 0 {
			developerReject(w, http.StatusUnauthorized, 0)
			return
		}
		var budget *developerBudget
		if !cfg.BatchOnly {
			budget = limits.request(id, cfg)
			if budget == nil {
				developerReject(w, http.StatusTooManyRequests, 2)
				return
			}
			defer limits.finishRequest(budget)
		}
		if media, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type")); media != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 8192))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
			return
		}
		names := developerInput(body, cfg.MaxBatch)
		if err != nil || names == nil {
			writeError(w, http.StatusBadRequest, "invalid_request")
			return
		}
		rows, work, duplicates := developerRows(names, cfg.TLDs)
		if status, retry := check(req.Context(), id, budget, rows, work); status != http.StatusOK {
			developerReject(w, status, retry)
			return
		}
		for i, first := range duplicates {
			rows[i] = rows[first]
			rows[i].Index = i
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": rows})
	})).ServeHTTP
}

func (r *domainResolver) manualBusy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.pending {
		if call.manual {
			return true
		}
	}
	return false
}

// Start independent registries together. Avoid filling every worker with
// queries for the same WHOIS host. RDAP-only names are grouped by suffix.
func (r *domainResolver) runDeveloperBatch(ctx context.Context, batch *developerBatch, rows []developerResult, work []int, cached resultCache) {
	active := make(map[string]bool)
	done := make(chan int, maxBatchLookups)
	server := func(i int) string {
		tld := registryTLD(rows[i].Domain)
		if host := whoisServers[tld]; host != "" {
			return host
		}
		return "rdap:" + tld
	}
	for len(work) > 0 || len(active) > 0 {
		for len(work) > 0 && len(active) < maxBatchLookups {
			if ctx.Err() != nil {
				for _, i := range work {
					rows[i].Error = "timeout"
				}
				work = nil
				break
			}
			pos := slices.IndexFunc(work, func(i int) bool { return !active[server(i)] })
			if pos < 0 {
				break
			}
			i := work[pos]
			work = slices.Delete(work, pos, pos+1)
			active[server(i)] = true
			call := r.join(lookupKey{domain: rows[i].Domain, summary: true}, ctx)
			go func() {
				r.developerCheck(ctx, batch, &rows[i], call, cached)
				done <- i
			}()
		}
		if len(active) > 0 {
			i := <-done
			delete(active, server(i))
		}
	}
}

func (r *domainResolver) developerCheck(ctx context.Context, batch *developerBatch, row *developerResult, call *lookupCall, cached resultCache) {
	// Keep the reservation until dispatch. An already paused host, or a
	// cancellation in the queue, should not consume the token's allowance.
	if batch.budget != nil {
		select {
		case <-call.started:
		case <-call.done:
		case <-ctx.Done():
		}
		select {
		case <-call.started:
			batch.startLookup()
		default:
		}
	}
	result, ok := r.wait(ctx, call)
	switch {
	case !ok:
		row.Error = "timeout"
	case result.Status == "registered" || result.Status == "reserved" || result.Status == "available":
		row.Status, row.CheckedAt = result.Status, result.CheckedAt
		if cached.rdb != nil {
			select {
			case cacheWriters <- struct{}{}:
				defer func() { <-cacheWriters }()
				cached.store(ctx, result, true)
			default:
			}
		}
	case result.upstreamLimited:
		row.Error = "upstream_limited"
	default:
		row.Error = "lookup_failed"
	}
}
