package main

import (
	"math"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

const (
	developerRequestBurst = 3
	developerMaxBatches   = 4
)

// Only authenticated IDs get a budget. No credentials, visitor IPs or
// domain names are retained. Capacity and upstream pauses are site-wide.
type developerLimits struct {
	mu        sync.Mutex
	budgets   map[int64]*developerBudget
	nextSweep time.Time
	active    int
	retryAt   time.Time
}

type developerBudget struct {
	requests *rate.Limiter
	domains  *rate.Limiter
	pending  int // accepted requests, including those still reading a body
	reserved int // admitted but not yet started, across concurrent batches
}

func (l *developerLimits) request(id int64, cfg developerAPIConfig) *developerBudget {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if !now.Before(l.nextSweep) {
		// An idle, fully replenished bucket is equivalent to a fresh one.
		// Never reset a slow quota or detach an in-flight request.
		for key, b := range l.budgets {
			if b.pending == 0 && b.requests.TokensAt(now) >= developerRequestBurst && b.domains.TokensAt(now) >= float64(cfg.MaxBatch) {
				delete(l.budgets, key)
			}
		}
		l.nextSweep = now.Add(time.Minute)
	}
	b := l.budgets[id]
	if b == nil {
		b = &developerBudget{
			requests: rate.NewLimiter(rate.Every(2*time.Second), developerRequestBurst),
			domains:  rate.NewLimiter(rate.Limit(cfg.DomainsPerMinute)/60, cfg.MaxBatch),
		}
		l.budgets[id] = b
	}
	if b.pending >= developerRequestBurst || !b.requests.AllowN(now, 1) {
		return nil
	}
	b.pending++
	return b
}

func (l *developerLimits) finishRequest(b *developerBudget) {
	l.mu.Lock()
	b.pending--
	l.mu.Unlock()
}

type developerBatch struct {
	limits    *developerLimits
	budget    *developerBudget
	remaining int
}

// A nil budget skips Token quotas but still requires site capacity and
// respects registry pauses. Reserve quota atomically and spend it on dispatch.
func (l *developerLimits) admit(b *developerBudget, count int, manual bool) (*developerBatch, int, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Before(l.retryAt) {
		return nil, http.StatusServiceUnavailable, int(math.Ceil(l.retryAt.Sub(now).Seconds()))
	}
	// Leave headroom during manual searches without interrupting any
	// accepted batches. Manual WHOIS work also jumps ahead in the queue.
	capacity := developerMaxBatches
	if manual {
		capacity /= 2
	}
	if l.active >= capacity {
		return nil, http.StatusServiceUnavailable, 5
	}
	if b != nil {
		if missing := float64(count+b.reserved) - b.domains.TokensAt(now); missing > 0 {
			seconds := int(math.Ceil(missing / float64(b.domains.Limit())))
			return nil, http.StatusTooManyRequests, max(1, seconds)
		}
		b.reserved += count
	}
	l.active++
	return &developerBatch{limits: l, budget: b, remaining: count}, http.StatusOK, 0
}

func (b *developerBatch) finish() {
	b.limits.mu.Lock()
	b.limits.active--
	if b.budget != nil {
		b.budget.reserved -= b.remaining
	}
	b.limits.mu.Unlock()
}

func (b *developerBatch) startLookup() bool {
	b.limits.mu.Lock()
	defer b.limits.mu.Unlock()
	now := time.Now()
	if now.Before(b.limits.retryAt) {
		return false
	}
	if b.budget != nil {
		// Admission guaranteed enough tokens for every reservation.
		b.budget.domains.AllowN(now, 1)
		b.budget.reserved--
		b.remaining--
	}
	return true
}

func (l *developerLimits) pause() {
	l.mu.Lock()
	l.retryAt = time.Now().Add(30 * time.Second)
	l.mu.Unlock()
}

func (l *developerLimits) paused() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(l.retryAt)
}
