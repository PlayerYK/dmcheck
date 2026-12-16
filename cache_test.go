package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"
)

// Intercept client commands before they reach the network.
type cacheHook redis.ProcessHook

func (h cacheHook) DialHook(next redis.DialHook) redis.DialHook     { return next }
func (h cacheHook) ProcessHook(redis.ProcessHook) redis.ProcessHook { return redis.ProcessHook(h) }
func (h cacheHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func fakeCache(t *testing.T, hook cacheHook) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: "/dev/null"})
	client.AddHook(hook)
	t.Cleanup(func() { client.Close() })
	return client
}

func TestReadCacheBatch(t *testing.T) {
	domains := []string{"miss.test", "broken.test", "other.test", "hit.test", "empty.test", "unknown.test"}
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		want := []any{"mget", "dq:miss.test", "dq:broken.test", "dq:other.test", "dq:hit.test", "dq:empty.test", "dq:unknown.test"}
		if !reflect.DeepEqual(cmd.Args(), want) {
			t.Fatalf("unexpected command: %v", cmd.Args())
		}
		cmd.(*redis.SliceCmd).SetVal([]any{
			nil, "{",
			`{"domain":"wrong.test","status":"registered","checked_at":"2000-01-01T00:00:00Z"}`,
			`{"domain":"hit.test","status":"registered","checked_at":"2000-01-01T00:00:00Z"}`,
			`{"domain":"empty.test","checked_at":"2000-01-01T00:00:00Z"}`,
			`{"domain":"unknown.test","status":"unknown","checked_at":"2000-01-01T00:00:00Z"}`,
		})
		return nil
	})
	got := readCache(t.Context(), rdb, domains)
	if len(got) != 1 || got["hit.test"].Status != "registered" {
		t.Fatalf("cache hits: %+v", got)
	}
}

func TestSummaryPreservesCacheCheckTime(t *testing.T) {
	var cached any
	var writes int
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "mget":
			cmd.(*redis.SliceCmd).SetVal([]any{cached})
		case "set":
			if cached == nil {
				cmd.(*redis.BoolCmd).SetVal(true)
				writes++
				cached = string(cmd.Args()[2].([]byte))
			}
		case "eval":
			args := cmd.Args()
			if args[2] != 1 || args[3] != "dq:abc.com" || args[4] != cached ||
				args[6] != (24*time.Hour).Milliseconds() {
				t.Errorf("unexpected conditional replacement: %v", args)
				return nil
			}
			writes++
			cached = string(args[5].([]byte))
		default:
			t.Errorf("unexpected command %s", cmd.Name())
		}
		return nil
	})
	synctest.Test(t, func(t *testing.T) {
		search := localResolver(t).handleSearch(rdb)
		check := func(want string, wantWrites int) {
			t.Helper()
			w := httptest.NewRecorder()
			search(w, httptest.NewRequest("GET", "/api/search?keyword=abc.com&mode=summary&stream=true", nil))
			line, _, _ := strings.Cut(w.Body.String(), "\n")
			var result DomainResult
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &result) != nil ||
				result.Status != "registered" || result.CheckedAt != want || writes != wantWrites {
				t.Fatalf("want checked_at %q and %d writes, got %q (%d writes)", want, wantWrites, line, writes)
			}
		}
		for i, old := range []any{
			nil,
			`{"domain":"abc.com","status":"reserved"}`,
			`{"domain":"abc.com","status":"registered","checked_at":"broken"}`,
			`{"domain":"abc.com","status":"reserved","checked_at":"9999-01-01T00:00:00Z"}`,
		} {
			cached = old
			stamp := checkedNow()
			check(stamp, i+1)
			time.Sleep(time.Minute)
			check(stamp, i+1)
		}
	})
}

func TestLiveAvailableInvalidatesRegistration(t *testing.T) {
	r := localResolver(t)
	invalidations := 0
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		if !reflect.DeepEqual(cmd.Args(), []any{"del", "dq:example.io"}) {
			t.Fatalf("unexpected command: %v", cmd.Args())
		}
		invalidations++
		return nil
	})
	w := httptest.NewRecorder()
	r.handleWhois(rdb)(w, httptest.NewRequest("GET", "/api/whois/example.io", nil))
	var row DomainResult
	if invalidations != 1 || json.Unmarshal(w.Body.Bytes(), &row) != nil || row.Status != "available" {
		t.Fatalf("invalidations %d, response %s", invalidations, w.Body)
	}
}

func TestCacheDetailWinsOverLateSummary(t *testing.T) {
	detail := DomainResult{
		Domain: "name.test", Status: "registered", CheckedAt: checkedNow(),
		Registered: "2001-01-01T00:00:00Z", Expires: "2099-01-01T00:00:00Z",
		Registrar: "Example", RawWhois: "private", Nameservers: []string{"ns.test"},
	}
	var value []byte
	writes := 0
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		writes++
		args := cmd.Args()
		if cmd.Name() != "set" || args[1] != "dq:name.test" {
			t.Fatalf("unexpected command: %v", args)
		}
		switch writes {
		case 1:
			if !reflect.DeepEqual(args[3:], []any{"ex", int64(AppConfig.RegisteredCacheTTL / time.Second)}) {
				t.Fatalf("invalid detail TTL: %v", args[3:])
			}
			value = args[2].([]byte)
		case 2:
			if !reflect.DeepEqual(args[3:], []any{"ex", int64(24 * time.Hour / time.Second), "nx"}) {
				t.Fatalf("summary could overwrite detail: %v", args[3:])
			}
		}
		return nil
	})
	setCache(t.Context(), rdb, detail, false)
	setCache(t.Context(), rdb, DomainResult{Domain: detail.Domain, Status: detail.Status, CheckedAt: detail.CheckedAt}, true)
	var saved map[string]string
	want := map[string]string{"domain": detail.Domain, "status": detail.Status, "registered": detail.Registered, "expires": detail.Expires, "checked_at": detail.CheckedAt}
	if writes != 2 || json.Unmarshal(value, &saved) != nil || !reflect.DeepEqual(saved, want) {
		t.Fatalf("unexpected writes (%d) or cached fields: %s", writes, value)
	}
}

func TestSlowCacheStillEmitsSummary(t *testing.T) {
	// A failed batch read should also suppress writes for the same batch.
	rdb := fakeCache(t, func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "mget" {
			t.Errorf("unexpected write after read timeout: %v", cmd.Args())
		}
		<-ctx.Done()
		return ctx.Err()
	})
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		start := time.Now()
		var first time.Duration
		ok := r.search(t.Context(), rdb, []string{"example.com"}, "", true, func(_ int, result DomainResult) error {
			first = time.Since(start)
			if result.Status != "registered" || result.RawWhois != "" {
				t.Errorf("unexpected summary: %+v", result)
			}
			return nil
		})
		if !ok || first != cacheTimeout || time.Since(start) != cacheTimeout {
			t.Fatalf("summary %v, first event %v, total %v", ok, first, time.Since(start))
		}
	})
}

func TestSlowCacheWriteDoesNotDelayRow(t *testing.T) {
	rdb := fakeCache(t, func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "mget" {
			cmd.(*redis.SliceCmd).SetVal([]any{nil})
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	})
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		start := time.Now()
		var sent bool
		ok := r.search(t.Context(), rdb, []string{"example.com"}, "", true, func(_ int, _ DomainResult) error {
			sent = time.Since(start) == 0
			return nil
		})
		if !ok || !sent || time.Since(start) != cacheTimeout {
			t.Fatalf("summary %v, sent immediately %v, total %v", ok, sent, time.Since(start))
		}
	})
}
