package main

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

const lookupTimeout = 15 * time.Second

// A rate-limit response applies only to the service that sent it. WHOIS
// and RDAP keep separate tables, even for the same registry.
type registryCooldown struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func (c *registryCooldown) paused(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Before(c.until[host])
}

func (c *registryCooldown) pause(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = make(map[string]time.Time)
	}
	now := time.Now()
	for name, expiry := range c.until {
		if !now.Before(expiry) {
			delete(c.until, name)
		}
	}
	c.until[host] = now.Add(30 * time.Second)
}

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

// A submitted web search can join an API lookup that's still in the queue.
func (q *whoisQueue) promote(slot *whoisSlot) {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := slices.Index(q.waiting, slot)
	if i < 0 || !slot.preview {
		return
	}
	slot.preview = false
	for i > 0 && q.waiting[i-1].preview {
		q.waiting[i], q.waiting[i-1] = q.waiting[i-1], slot
		i--
	}
}

type lookupKey struct {
	domain  string
	summary bool
}

type lookupCall struct {
	key     lookupKey
	cancel  context.CancelFunc
	waiters int
	manual  bool
	slot    *whoisSlot
	owner   context.Context // only until a second waiter joins
	started chan struct{}
	done    chan struct{}
	result  DomainResult
}

type domainResolver struct {
	whois         func(context.Context, string, string, time.Duration) (string, error)
	rdap          func(context.Context, string, time.Duration) (DomainResult, error)
	queue         whoisQueue
	whoisCooldown registryCooldown
	apiRDAP       chan struct{}

	mu      sync.Mutex
	pending map[lookupKey]*lookupCall
}

func newDomainResolver() *domainResolver {
	return &domainResolver{
		whois:   whoisQuery,
		rdap:    rdapQuery,
		apiRDAP: make(chan struct{}, rdapConcurrency-1),
		queue:   whoisQueue{busy: make(map[string]bool), spacing: 100 * time.Millisecond},
		pending: make(map[lookupKey]*lookupCall),
	}
}

var defaultResolver = newDomainResolver()

// Share only live work of the same depth. A details request must never join
// a list lookup which intentionally skips registrar data.
func (r *domainResolver) start(key lookupKey) *lookupCall {
	return r.join(key, nil)
}

// The transport signals the first actual dispatch, after queueing and
// cooldown checks. Both protocols share this signal, including fallbacks.
type lookupDispatchKey struct{}

func dispatchLookup(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	dispatch, _ := ctx.Value(lookupDispatchKey{}).(func() bool)
	return dispatch == nil || dispatch()
}

func (r *domainResolver) join(key lookupKey, apiCtx context.Context) *lookupCall {
	api := apiCtx != nil
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing := r.pending[key]; existing != nil {
		existing.waiters++
		existing.owner = nil
		if !api {
			existing.manual = true
			if existing.slot != nil {
				r.queue.promote(existing.slot)
			}
		}
		return existing
	}

	// The lookup belongs to all waiters, not to the first HTTP request.
	ctx, cancel := context.WithCancel(context.Background())
	call := &lookupCall{key: key, cancel: cancel, waiters: 1, manual: !api, owner: apiCtx,
		started: make(chan struct{}), done: make(chan struct{})}
	ctx = context.WithValue(ctx, lookupDispatchKey{}, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		// The only waiter can cancel before its wait goroutine wakes up.
		if call.owner != nil && call.owner.Err() != nil {
			cancel()
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		select {
		case <-call.started:
		default:
			close(call.started)
		}
		return true
	})
	r.pending[key] = call
	var slot *whoisSlot
	if server := whoisServers[registryTLD(key.domain)]; server != "" {
		slot = r.queue.reserve(server, api)
		call.slot = slot
	}
	go func() {
		defer cancel()
		call.result = r.resolve(ctx, key, slot, api)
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

// Parse before releasing the host slot so the next waiter observes any pause.
// Only a successful, empty WHOIS response is eligible for an empty-read retry.
func (r *domainResolver) query(ctx context.Context, domain string, slot *whoisSlot) (DomainResult, string, bool) {
	defer r.queue.release(slot)
	unknown := DomainResult{Domain: domain, Status: "unknown"}
	select {
	case <-slot.ready:
	case <-ctx.Done():
		return unknown, "", false
	}
	if ctx.Err() != nil {
		return unknown, "", false
	}
	if r.whoisCooldown.paused(slot.server) {
		unknown.NoRetry, unknown.upstreamLimited = true, true
		return unknown, "", false
	}
	if !dispatchLookup(ctx) {
		return unknown, "", false
	}
	raw, err := r.whois(ctx, domain, slot.server, lookupTimeout)
	if err != nil {
		return unknown, "", false
	}
	if strings.TrimSpace(raw) == "" {
		return unknown, "", true
	}
	result, referral := parseWhoisRaw(domain, raw)
	if result.upstreamLimited {
		r.whoisCooldown.pause(slot.server)
	}
	if result.Status != "unknown" {
		result.RawWhois = raw
	}
	return result, referral, false
}

func (r *domainResolver) registry(ctx context.Context, domain string, slot *whoisSlot) (DomainResult, string) {
	result, referral, empty := r.query(ctx, domain, slot)
	if empty {
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
			result, referral, _ = r.query(ctx, domain, r.queue.reserve(slot.server, slot.preview))
		}
	}
	return result, referral
}

func (r *domainResolver) resolve(ctx context.Context, key lookupKey, slot *whoisSlot, api bool) DomainResult {
	result := DomainResult{Domain: key.domain, Status: "unknown"}
	if slot != nil {
		var referral string
		result, referral = r.registry(ctx, key.domain, slot)
		if key.summary && result.Status != "unknown" {
			result.RawWhois = ""
			return result
		}
		if result.Status == "registered" && referral != "" && referral != slot.server && ctx.Err() == nil {
			ref, _, _ := r.query(ctx, key.domain, r.queue.enqueue(referral))
			if ref.Status == "registered" {
				mergeWhoisResults(&result, &ref)
				result.RawWhois = ref.RawWhois
			}
		}
	}
	if ctx.Err() != nil || (result.Status != "unknown" && !result.missingInfo()) {
		return result
	}

	// Reserve at least one RDAP slot for web searches and details, even
	// when multiple API batches all need the fallback at once.
	if api {
		select {
		case r.apiRDAP <- struct{}{}:
			defer func() { <-r.apiRDAP }()
		case <-ctx.Done():
			return result
		}
	}
	record, err := r.rdap(ctx, key.domain, lookupTimeout)
	if result.Status == "unknown" {
		if err == nil && record.Status != "unknown" {
			return record
		}
		// The UI can offer manual inspection without hammering a registry
		// that rejected the request or does not support this suffix.
		result.NoRetry = key.summary && (result.NoRetry || record.NoRetry)
		result.upstreamLimited = result.upstreamLimited || record.upstreamLimited
	} else if err == nil && record.Status == "registered" {
		mergeWhoisResults(&result, &record)
	}
	return result
}
