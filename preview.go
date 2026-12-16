package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

const (
	previewLimit   = 3
	previewTimeout = 2500 * time.Millisecond
)

type previewInput struct {
	Keyword string   `json:"keyword"`
	TLDs    []string `json:"tlds"`
	Live    bool     `json:"live"`
}

// No default suffix expansion. A partial name may go only to explicitly
// enabled registries, including exact compound suffixes.
func (p previewInput) domains(allowed []string) []string {
	keyword := normalizeDomain(p.Keyword)
	if len(keyword) < 3 || !isValidDomainLabel(keyword) || len(p.TLDs) > previewLimit {
		return nil
	}
	var domains []string
	for _, suffix := range p.TLDs {
		suffix = strings.TrimPrefix(normalizeDomain(suffix), ".")
		if !slices.Contains(allowed, suffix) || len(keyword)+1+len(suffix) > 253 {
			return nil
		}
		domain := keyword + "." + suffix
		if !slices.Contains(domains, domain) {
			domains = append(domains, domain)
		}
	}
	return domains
}

type previewRow struct {
	DomainResult
	Source string `json:"source,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func skippedPreview(domain, reason string) previewRow {
	return previewRow{DomainResult: DomainResult{Domain: domain, Status: "skipped"}, Reason: reason}
}

func (r *domainResolver) handlePreview(rdb *redis.Client, limiter *RateLimiter, allowed []string, live bool) http.HandlerFunc {
	// Serialize only registry work. Even during a cooldown, concurrent
	// requests can read cached rows without spending any lookup tokens.
	var upstream sync.Mutex
	var retryAt time.Time
	sharedBudget := rate.NewLimiter(1, 6)
	lookup := func(ctx context.Context, domain, ip string) previewRow {
		if !upstream.TryLock() {
			return skippedPreview(domain, "busy")
		}
		defer upstream.Unlock()
		if time.Now().Before(retryAt) {
			return skippedPreview(domain, "cooldown")
		}
		r.mu.Lock()
		busy := len(r.pending) != 0
		r.mu.Unlock()
		if busy || ctx.Err() != nil {
			return skippedPreview(domain, "busy")
		}
		if sharedBudget.Tokens() < 1 || !limiter.getVisitor(ip).previewDomains.Allow() {
			return skippedPreview(domain, "budget")
		}
		sharedBudget.Allow() // No other lookup can spend the token under this lock.

		var slot *whoisSlot
		if server := whoisServers[registryTLD(domain)]; server != "" {
			slot = r.queue.reserve(server, true)
		}
		result := r.previewOne(ctx, domain, slot).summary()
		result.CheckedAt = checkedNow()
		if result.NoRetry {
			retryAt = time.Now().Add(30 * time.Second)
		} else if result.Status == "unknown" && ctx.Err() != context.Canceled {
			retryAt = time.Now().Add(5 * time.Second)
		}
		return previewRow{DomainResult: result, Source: "live"}
	}

	return func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if req.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		mediaType, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "expected JSON")
			return
		}
		var input previewInput
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 2048))
		if err != nil || json.Unmarshal(body, &input) != nil {
			writeError(w, http.StatusBadRequest, "invalid preview")
			return
		}
		domains := input.domains(allowed)
		if len(domains) == 0 {
			writeError(w, http.StatusBadRequest, "invalid preview")
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), previewTimeout)
		defer cancel()
		cached := readCache(ctx, rdb, domains)
		if rdb != nil && cached == nil {
			// A cache outage must never shift all this traffic onto registries.
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusServiceUnavailable, "preview paused")
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("X-Accel-Buffering", "no")
		enc := json.NewEncoder(w)
		rc := http.NewResponseController(w)
		emit := func(row previewRow) bool {
			return req.Context().Err() == nil && enc.Encode(row) == nil && rc.Flush() == nil
		}

		// Answer every local row before the first network lookup. Both the
		// operator and the current page must have opted in to going live.
		var candidate string
		for _, domain := range domains {
			var row previewRow
			if hit, ok := cached[domain]; ok && hit.CheckedAt != "" {
				row = previewRow{DomainResult: hit.summary(), Source: "cache"}
			} else if !live || !input.Live {
				row = skippedPreview(domain, "cache_miss")
			} else if candidate == "" {
				candidate = domain
				continue
			} else {
				row = skippedPreview(domain, "batch_limit")
			}
			if !emit(row) {
				return
			}
		}
		if candidate != "" && req.Context().Err() == nil {
			emit(lookup(ctx, candidate, extractIP(req)))
		}
	}
}

// One source per candidate. Do not follow referrals, fill missing fields,
// retry empty responses or persist intermediate input in the result cache.
func (r *domainResolver) previewOne(ctx context.Context, domain string, slot *whoisSlot) DomainResult {
	if slot != nil {
		if raw, err := r.query(ctx, domain, slot); err == nil {
			return parseWhoisResponse(domain, raw)
		}
	} else if ctx.Err() == nil {
		result, err := r.rdap(ctx, domain, previewTimeout)
		if err == nil || result.NoRetry {
			return result
		}
	}
	return DomainResult{Domain: domain, Status: "unknown"}
}
