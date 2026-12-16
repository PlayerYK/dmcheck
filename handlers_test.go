package main

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestWebBatchLimit(t *testing.T) {
	suffixes := make([]string, maxSearchTLDs)
	for i := range suffixes {
		suffixes[i] = fmt.Sprintf("tld%d", i)
	}
	raw := strings.Join(suffixes, ",")
	if list, err := searchTLDs("name", raw+",.TLD1"); err != nil || len(list) != maxSearchTLDs {
		t.Fatalf("duplicate consumed a slot: count=%d err=%v", len(list), err)
	}
	original := DefaultTLDs
	t.Cleanup(func() { DefaultTLDs = original })
	DefaultTLDs = append(suffixes, "extra")
	for _, input := range []string{raw + ",extra", ""} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/search?keyword=name&stream=true&tlds="+input, nil)
		handleSearch(nil)(w, req)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "too many TLDs") {
			t.Fatalf("expected rejection before SSE, got %d %s", w.Code, w.Body.String())
		}
	}
}

func TestWebDeadlinesPreservePartialResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		r.rdap = func(ctx context.Context, _ string, _ time.Duration) (DomainResult, error) {
			<-ctx.Done()
			return DomainResult{}, ctx.Err()
		}
		for _, path := range []string{"/api/search?keyword=slow.app", "/api/whois/slow.app", "/api/search?keyword=slow&tlds=io,app&stream=true"} {
			handler := r.handleSearch(nil)
			if strings.HasPrefix(path, "/api/whois/") {
				handler = r.handleWhois(nil)
			}
			start := time.Now()
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest("GET", path, nil))
			synctest.Wait() // Let canceled lookup waiters detach from the shared work.
			if time.Since(start) != webLookupTimeout || r.manualBusy() {
				t.Fatalf("%s after %s: pending=%v", path, time.Since(start), r.manualBusy())
			}
			if strings.Contains(path, "stream=true") {
				if w.Code != 200 || !strings.Contains(w.Body.String(), "slow.io") || strings.Contains(w.Body.String(), "event: done") {
					t.Fatalf("expected interrupted output: %d %s", w.Code, w.Body.String())
				}
			} else if w.Code != 504 {
				t.Fatalf("expected a timeout before the first result, got %d", w.Code)
			}
		}
	})
}

func TestRegistryResponseLimit(t *testing.T) {
	body := strings.Repeat("x", maxRegistryBytes)
	if data, err := readRegistryResponse(strings.NewReader(body)); err != nil || len(data) != maxRegistryBytes {
		t.Fatalf("at limit: size=%d err=%v", len(data), err)
	}
	if data, err := readRegistryResponse(strings.NewReader(body + "x")); err == nil || data != nil {
		t.Fatal("oversized replies must never return partial data")
	}
}

func TestCacheTTLPolicy(t *testing.T) {
	oldConfig := AppConfig
	defer func() { AppConfig = oldConfig }()

	AppConfig.AvailableCacheTTL = 0
	AppConfig.RegisteredCacheTTL = 90 * 24 * time.Hour
	now := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		result DomainResult
		want   time.Duration
		ok     bool
	}{
		{
			name:   "available disabled by default",
			result: DomainResult{Status: "available"},
			ok:     false,
		},
		{
			name:   "unknown is not cached",
			result: DomainResult{Status: "unknown"},
			ok:     false,
		},
		{
			name:   "reserved uses registered ttl",
			result: DomainResult{Status: "reserved"},
			want:   90 * 24 * time.Hour,
			ok:     true,
		},
		{
			name:   "registered caps at ninety days",
			result: DomainResult{Status: "registered", Expires: now.Add(120 * 24 * time.Hour).Format(time.RFC3339)},
			want:   90 * 24 * time.Hour,
			ok:     true,
		},
		{
			name:   "registered refreshes before expiry",
			result: DomainResult{Status: "registered", Expires: now.Add(10 * 24 * time.Hour).Format(time.RFC3339)},
			want:   9 * 24 * time.Hour,
			ok:     true,
		},
		{
			name:   "registered near expiry falls back to one hour",
			result: DomainResult{Status: "registered", Expires: now.Add(12 * time.Hour).Format(time.RFC3339)},
			want:   time.Hour,
			ok:     true,
		},
		{
			name:   "registered without expiry uses one day",
			result: DomainResult{Status: "registered"},
			want:   24 * time.Hour,
			ok:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.result.CheckedAt = now.Format(time.RFC3339)
			got, ok := cacheTTL(tt.result, now)
			if ok != tt.ok {
				t.Fatalf("cacheTTL ok = %v, want %v", ok, tt.ok)
			}
			if got != tt.want {
				t.Fatalf("cacheTTL ttl = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCacheRequiresObservationTime(t *testing.T) {
	now := time.Now()
	for _, stamp := range []string{"", "invalid", "0001-01-01T00:00:00Z", now.Add(time.Hour).Format(time.RFC3339)} {
		if _, ok := cacheTTL(DomainResult{Status: "reserved", CheckedAt: stamp}, now); ok {
			t.Errorf("accepted invalid checked_at %q", stamp)
		}
	}
}

func TestRegisteredCacheTTLUpperBound(t *testing.T) {
	oldConfig := AppConfig
	t.Cleanup(func() { AppConfig = oldConfig })
	now := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)
	AppConfig.RegisteredCacheTTL = 10 * time.Minute
	for _, expires := range []string{
		"", "invalid",
		now.Add(12 * time.Hour).Format(time.RFC3339),
		now.Add(24*time.Hour + time.Minute).Format(time.RFC3339),
		now.Add(48 * time.Hour).Format(time.RFC3339),
	} {
		row := DomainResult{Status: "registered", CheckedAt: now.Format(time.RFC3339), Expires: expires}
		if ttl, ok := cacheTTL(row, now); !ok || ttl != AppConfig.RegisteredCacheTTL {
			t.Errorf("expires %q: ttl %v, cacheable %v", expires, ttl, ok)
		}
	}
	for _, status := range []string{"reserved", "registered"} {
		AppConfig.RegisteredCacheTTL = time.Microsecond
		if _, ok := cacheTTL(DomainResult{Status: status, CheckedAt: now.Format(time.RFC3339)}, now); ok {
			t.Errorf("TTL below Redis precision must not be rounded up for %s", status)
		}
	}
}

func TestAvailableCacheTTLCanBeEnabled(t *testing.T) {
	oldConfig := AppConfig
	defer func() { AppConfig = oldConfig }()

	AppConfig.AvailableCacheTTL = 15 * time.Minute
	got, ok := cacheTTL(DomainResult{Status: "available", CheckedAt: checkedNow()}, time.Now())
	if !ok {
		t.Fatal("cacheTTL did not enable available caching")
	}
	if got != 15*time.Minute {
		t.Fatalf("cacheTTL ttl = %v, want %v", got, 15*time.Minute)
	}
}
