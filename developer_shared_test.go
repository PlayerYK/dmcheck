package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestDeveloperAndWebSharedCache(t *testing.T) {
	r := localResolver(t)
	const hit = `{"domain":"old.com","status":"registered","checked_at":"2025-01-01T12:34:56Z"}`
	var stored string
	var calls atomic.Int32
	r.whois = func(ctx context.Context, domain, host string, timeout time.Duration) (string, error) {
		calls.Add(1)
		return "Domain Name: " + domain + "\nRegistrar: not-in-summary", nil
	}
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			var data []any
			for _, key := range cmd.Args()[1:] {
				switch key {
				case "dq:old.com":
					data = append(data, hit)
				case "dq:new.com":
					var entry any = `{"domain":"new.com","status":"reserved"}`
					if stored != "" {
						entry = stored
					}
					data = append(data, entry)
				default:
					t.Errorf("invalid, duplicate or disallowed name reached cache: %v", key)
				}
			}
			cmd.(*redis.SliceCmd).SetVal(data)
		case "eval":
			if cmd.Args()[3] != "dq:new.com" || stored != "" || cmd.Args()[4] != `{"domain":"new.com","status":"reserved"}` {
				t.Errorf("unexpected cache repair %v", cmd.Args())
			}
			stored = string(cmd.Args()[5].([]byte))
		default:
			t.Errorf("unexpected cache command %s", cmd.Name())
		}
		return nil
	})
	cfg := developerConfig("com")
	cfg.MaxBatch, cfg.DomainsPerMinute = 4, 1
	handler := r.developerHandler(cfg, developerTestTokens{"token-a": 1}, rdb)
	body := `{"domains":["OLD.com.","old.com","new.com","private.net"]}`
	rows := developerResults(t, developerResponse(handler, body), 4)
	if rows[0].CheckedAt != "2025-01-01T12:34:56Z" || rows[1].CheckedAt != rows[0].CheckedAt ||
		rows[2].Status != "registered" || rows[3].Error != "unsupported_suffix" || calls.Load() != 1 ||
		stored == "" || strings.Contains(stored, "not-in-summary") {
		t.Fatalf("wrong cache projection: %+v (%s)", rows, stored)
	}
	web := httptest.NewRecorder()
	r.handleSearch(rdb)(web, httptest.NewRequest("GET", "/api/search?keyword=new.com&mode=summary", nil))
	if !strings.Contains(web.Body.String(), rows[2].CheckedAt) || calls.Load() != 1 {
		t.Fatalf("web did not reuse the API summary: %s", web.Body)
	}
	for range 2 {
		developerResults(t, developerResponse(handler, body), 4)
	}
	if calls.Load() != 1 {
		t.Fatal("cache hit queried an upstream")
	}
}

func TestDeveloperCacheOutage(t *testing.T) {
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "mget" {
			t.Error("attempted a write during outage")
		}
		return errors.New("offline")
	})
	h := localResolver(t).developerHandler(developerConfig("*"), developerTestTokens{"token-a": 1}, rdb)
	rows := developerResults(t, developerResponse(h, `{"domains":["a.com"]}`), 1)
	if rows[0].Status != "registered" {
		t.Fatal(rows)
	}
}

func TestDeveloperSharesLiveSummaryWithWeb(t *testing.T) {
	for _, apiFirst := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			r := localResolver(t)
			var calls atomic.Int32
			release := make(chan struct{})
			r.whois = func(ctx context.Context, domain, host string, timeout time.Duration) (string, error) {
				calls.Add(1)
				select {
				case <-release:
					return "Status: free", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			w := httptest.NewRecorder()
			handler := developerTestHandler(r, developerConfig("*"))
			webCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			api := func() {
				go handler(w, developerRequest(`{"domains":["shared.com"]}`))
				synctest.Wait()
			}
			key := lookupKey{domain: "shared.com", summary: true}
			if apiFirst {
				api()
			}
			web := r.start(key)
			synctest.Wait()
			if !apiFirst {
				api()
			}
			if calls.Load() != 1 || web.waiters != 2 || !r.manualBusy() {
				t.Error("web and API did not share one live lookup")
			}
			if apiFirst {
				time.Sleep(developerBatchTimeout)
				synctest.Wait()
				close(release)
				result, ok := r.wait(webCtx, web)
				if !ok || result.Status != "available" || developerResults(t, w, 1)[0].Error != "timeout" {
					t.Fatal("API timeout canceled a web lookup")
				}
			} else {
				cancel()
				r.wait(webCtx, web)
				close(release)
				synctest.Wait()
				if developerResults(t, w, 1)[0].Status != "available" {
					t.Fatal("web cancellation canceled an API lookup")
				}
			}
			if calls.Load() != 1 {
				t.Fatal("duplicate registry work")
			}
		})
	}
}

func TestDeveloperFallbackReservesRDAPForWeb(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		release := make(chan struct{})
		r.whois = func(context.Context, string, string, time.Duration) (string, error) {
			return "", errors.New("WHOIS unavailable")
		}
		r.rdap = func(ctx context.Context, domain string, _ time.Duration) (DomainResult, error) {
			calls.Add(1)
			if domain != "user.dev" {
				<-release
			}
			return DomainResult{Domain: domain, Status: "available"}, nil
		}
		h := developerTestHandler(r, developerConfig("*"))
		w := httptest.NewRecorder()
		go h(w, developerRequest(`{"domains":["a.com","b.io","c.uk","d.app","e.dev","f.xyz"]}`))
		synctest.Wait()
		if calls.Load() != rdapConcurrency-1 {
			t.Error("API calls should leave one RDAP slot for the web")
		}
		web := r.start(lookupKey{domain: "user.dev", summary: true})
		synctest.Wait()
		if calls.Load() != rdapConcurrency {
			t.Error("web lookup could not start")
		}
		close(release)
		synctest.Wait()
		if result, ok := r.wait(t.Context(), web); !ok || result.Status != "available" {
			t.Fatal(result)
		}
		for _, row := range developerResults(t, w, 6) {
			if row.Status != "available" {
				t.Error(row)
			}
		}
	})
}

func TestDeveloperFreshAvailabilityInvalidatesLegacyReservation(t *testing.T) {
	const old = `{"domain":"littleletter.org","status":"reserved"}`
	var removed bool
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			cmd.(*redis.SliceCmd).SetVal([]any{old})
		case "eval":
			args := cmd.Args()
			if args[3] != "dq:littleletter.org" || args[4] != old || len(args) != 5 || !strings.Contains(args[1].(string), "'DEL'") {
				t.Errorf("must compare the old value before evicting it: %v", args)
			}
			removed = true
		default:
			t.Errorf("available results must not be cached by default: %s", cmd.Name())
		}
		return nil
	})
	r := localResolver(t)
	whoisServers["org"] = "shared"
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		return "NOT FOUND\nAll rights reserved.", nil
	}
	h := r.developerHandler(developerConfig("*"), developerTestTokens{"token-a": 1}, rdb)
	row := developerResults(t, developerResponse(h, `{"domains":["littleletter.org"]}`), 1)[0]
	if row.Status != "available" || !removed {
		t.Fatalf("stale reservation won over fresh status: %+v", row)
	}
}

func TestDeveloperCachedBatchAfterDomainBudgetExhausted(t *testing.T) {
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			if cmd.Args()[1] == "dq:saved.com" {
				cmd.(*redis.SliceCmd).SetVal([]any{`{"domain":"saved.com","status":"registered","checked_at":"2025-01-01T12:34:56Z"}`})
			} else {
				cmd.(*redis.SliceCmd).SetVal([]any{nil})
			}
		case "set":
			cmd.(*redis.BoolCmd).SetVal(true)
		default:
			t.Errorf("unexpected operation %s", cmd.Name())
		}
		return nil
	})
	cfg := developerConfig("*")
	cfg.MaxBatch, cfg.DomainsPerMinute = 1, 1
	h := localResolver(t).developerHandler(cfg, developerTestTokens{"token-a": 1}, rdb)
	developerResults(t, developerResponse(h, `{"domains":["first.com"]}`), 1)
	if row := developerResults(t, developerResponse(h, `{"domains":["saved.com"]}`), 1)[0]; row.CheckedAt != "2025-01-01T12:34:56Z" {
		t.Fatal(row)
	}
	if w := developerResponse(h, `{"domains":["again.com"]}`); w.Code != 429 {
		t.Error("expected a live lookup to require quota")
	}
}
