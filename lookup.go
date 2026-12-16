package main

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

const lookupTimeout = 15 * time.Second

// Admission is ordered before starting goroutines. A busy server is skipped so
// that e.g. a pending .net query never blocks an unrelated registry.
type whoisQueue struct {
	mu      sync.Mutex
	waiting []*whoisSlot
	busy    map[string]bool
	spacing time.Duration
	cooling bool
}

type whoisSlot struct {
	server  string
	ready   chan struct{}
	preview bool
}

func (q *whoisQueue) enqueue(server string) *whoisSlot {
	return q.reserve(server, false)
}

func (q *whoisQueue) reserve(server string, preview bool) *whoisSlot {
	slot := &whoisSlot{server: server, ready: make(chan struct{}), preview: preview}
	q.mu.Lock()
	// Manual searches and details always go ahead of queued previews.
	i := len(q.waiting)
	for !preview && i > 0 && q.waiting[i-1].preview {
		i--
	}
	q.waiting = slices.Insert(q.waiting, i, slot)
	q.dispatch()
	q.mu.Unlock()
	return slot
}

// Called with q.mu held. Keep the global spacing and one connection per
// server, including registrar referrals and retries.
func (q *whoisQueue) dispatch() {
	if q.cooling {
		return
	}
	for i, slot := range q.waiting {
		if q.busy[slot.server] {
			continue
		}
		q.waiting = slices.Delete(q.waiting, i, i+1)
		q.busy[slot.server] = true
		close(slot.ready)
		if q.spacing > 0 {
			q.cooling = true
			time.AfterFunc(q.spacing, func() {
				q.mu.Lock()
				q.cooling = false
				q.dispatch()
				q.mu.Unlock()
			})
		}
		return
	}
}

func (q *whoisQueue) release(slot *whoisSlot) {
	q.mu.Lock()
	defer q.mu.Unlock()
	select {
	case <-slot.ready:
		delete(q.busy, slot.server)
	default: // Canceled while still queued.
		i := slices.Index(q.waiting, slot)
		q.waiting = slices.Delete(q.waiting, i, i+1)
	}
	q.dispatch()
}

type lookupKey struct {
	domain  string
	summary bool
}

type lookupCall struct {
	key     lookupKey
	cancel  context.CancelFunc
	waiters int
	done    chan struct{}
	result  DomainResult
}

type domainResolver struct {
	whois func(context.Context, string, string, time.Duration) (string, error)
	rdap  func(context.Context, string, time.Duration) (DomainResult, error)
	queue whoisQueue

	mu      sync.Mutex
	pending map[lookupKey]*lookupCall
}

func newDomainResolver() *domainResolver {
	return &domainResolver{
		whois:   whoisQuery,
		rdap:    rdapQuery,
		queue:   whoisQueue{busy: make(map[string]bool), spacing: 100 * time.Millisecond},
		pending: make(map[lookupKey]*lookupCall),
	}
}

var defaultResolver = newDomainResolver()

// Share only live work of the same depth. A details request must never join
// a list lookup which intentionally skips registrar data.
func (r *domainResolver) start(key lookupKey) *lookupCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.pending[key]; existing != nil {
		existing.waiters++
		return existing
	}

	// The lookup belongs to all waiters, not to the first HTTP request.
	ctx, cancel := context.WithCancel(context.Background())
	call := &lookupCall{key: key, cancel: cancel, waiters: 1, done: make(chan struct{})}
	r.pending[key] = call
	var slot *whoisSlot
	if server := whoisServers[registryTLD(key.domain)]; server != "" {
		slot = r.queue.enqueue(server)
	}
	go func() {
		defer cancel()
		call.result = r.resolve(ctx, key, slot)
		call.result.CheckedAt = checkedNow()
		r.mu.Lock()
		if r.pending[key] == call {
			delete(r.pending, key)
		}
		close(call.done)
		r.mu.Unlock()
	}()
	return call
}

func (r *domainResolver) wait(ctx context.Context, call *lookupCall) (DomainResult, bool) {
	select {
	case <-call.done:
		return call.result, ctx.Err() == nil
	case <-ctx.Done():
		r.mu.Lock()
		call.waiters--
		if call.waiters == 0 && r.pending[call.key] == call {
			delete(r.pending, call.key)
			call.cancel()
		}
		r.mu.Unlock()
		return DomainResult{}, false
	}
}

func (r *domainResolver) query(ctx context.Context, domain string, slot *whoisSlot) (string, error) {
	defer r.queue.release(slot)
	select {
	case <-slot.ready:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.whois(ctx, domain, slot.server, lookupTimeout)
}

func (r *domainResolver) registry(ctx context.Context, domain string, slot *whoisSlot) (DomainResult, string) {
	raw, err := r.query(ctx, domain, slot)
	if err == nil && strings.TrimSpace(raw) == "" {
		select {
		case <-ctx.Done():
			return DomainResult{Domain: domain, Status: "unknown"}, ""
		case <-time.After(500 * time.Millisecond):
			raw, err = r.query(ctx, domain, r.queue.enqueue(slot.server))
		}
	}
	if err != nil {
		return DomainResult{Domain: domain, Status: "unknown"}, ""
	}
	result, referral := parseWhoisRaw(domain, raw)
	if result.Status != "unknown" {
		result.RawWhois = raw
	}
	return result, referral
}

func (r *domainResolver) resolve(ctx context.Context, key lookupKey, slot *whoisSlot) DomainResult {
	result := DomainResult{Domain: key.domain, Status: "unknown"}
	if slot != nil {
		var referral string
		result, referral = r.registry(ctx, key.domain, slot)
		if key.summary && result.Status != "unknown" {
			result.RawWhois = ""
			return result
		}
		if result.Status == "registered" && referral != "" && referral != slot.server && ctx.Err() == nil {
			raw, err := r.query(ctx, key.domain, r.queue.enqueue(referral))
			if err == nil && raw != "" {
				ref := parseWhoisResponse(key.domain, raw)
				if ref.Status == "registered" {
					mergeWhoisResults(&result, &ref)
					result.RawWhois = raw
				}
			}
		}
	}
	if ctx.Err() != nil || (result.Status != "unknown" && !result.missingInfo()) {
		return result
	}

	record, err := r.rdap(ctx, key.domain, lookupTimeout)
	if result.Status == "unknown" {
		if err == nil && record.Status != "unknown" {
			return record
		}
		// The UI can offer manual inspection without hammering a registry
		// that rejected the request or does not support this suffix.
		result.NoRetry = key.summary && (result.NoRetry || record.NoRetry)
	} else if err == nil && record.Status == "registered" {
		mergeWhoisResults(&result, &record)
	}
	return result
}
