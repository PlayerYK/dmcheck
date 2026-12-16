package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"
)

func previewRequest(body string) *http.Request {
	req := httptest.NewRequest("POST", "/api/preview", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func previewLimiter() *RateLimiter {
	return &RateLimiter{visitors: make(map[string]*visitor)}
}

func TestPreviewInput(t *testing.T) {
	allowed := []string{"com", "net", "io", "co.uk"}
	input := previewInput{Keyword: " AbC ", TLDs: []string{".COM", "com", "co.uk"}}
	if got := input.domains(allowed); !slices.Equal(got, []string{"abc.com", "abc.co.uk"}) {
		t.Fatalf("normalized names: %v", got)
	}
	handler := localResolver(t).handlePreview(nil, previewLimiter(), allowed, true)
	for _, body := range []string{
		`{"keyword":"ab","tlds":["com"]}`,
		`{"tlds":["com"]}`,
		`{"keyword":"abc.com","tlds":["net"]}`,
		`{"keyword":"abc"}`,
		`{"keyword":"abc","tlds":["com","net","io","co.uk"]}`,
		`{"keyword":"abc","tlds":["com","uk"]}`,
		`{"keyword":"abc","tlds":["co"]}`,
		`{"keyword":"abc","tlds":["other.co.uk"]}`,
		`{"keyword":"abc","tlds":["com"]} {}`,
	} {
		w := httptest.NewRecorder()
		handler(w, previewRequest(body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d", body, w.Code)
		}
	}
}

func previewCache(t *testing.T, values ...any) *redis.Client {
	t.Helper()
	return fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "mget" || len(cmd.Args()) != len(values)+1 {
			t.Errorf("unexpected preview command: %v", cmd.Args())
			return nil
		}
		cmd.(*redis.SliceCmd).SetVal(values)
		return nil
	})
}

func previewRows(t *testing.T, w *httptest.ResponseRecorder) map[string]previewRow {
	t.Helper()
	if w.Code != 200 || !w.Flushed || w.Header().Get("Content-Type") != "application/x-ndjson" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preview response %d %v %s", w.Code, w.Header(), w.Body)
	}
	rows := make(map[string]previewRow)
	for line := range strings.Lines(w.Body.String()) {
		var row previewRow
		if !strings.HasSuffix(line, "\n") || json.Unmarshal([]byte(line), &row) != nil ||
			row.Domain == "" || row.Status == "" || rows[row.Domain].Domain != "" ||
			row.RawWhois != "" || row.Registrar != "" || len(row.Nameservers) != 0 || len(row.RegistrationOptions) != 0 {
			t.Fatalf("unexpected preview line: %q", line)
		}
		if row.Status != "skipped" {
			if _, err := time.Parse(time.RFC3339, row.CheckedAt); err != nil {
				t.Fatalf("invalid check time: %q", line)
			}
		} else if row.Reason == "" || row.CheckedAt != "" {
			t.Fatalf("invalid skip: %q", line)
		}
		rows[row.Domain] = row
	}
	return rows
}

const previewHit = `{"domain":"abc.co.uk","status":"reserved","checked_at":"2000-01-01T00:00:00.000Z","registrar":"private"}`

func TestPreviewRequiresBothLiveFlags(t *testing.T) {
	r := localResolver(t)
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		t.Fatal("unexpected WHOIS without opt-in")
		return "", nil
	}
	rdb := previewCache(t, `{"domain":"abc.com","status":"registered"}`,
		`{"domain":"abc.io","status":"registered","checked_at":"9999-01-01T00:00:00Z"}`, previewHit)
	limiter := previewLimiter()
	for _, tc := range []struct {
		live bool
		body string
	}{
		{true, `{"keyword":"abc","tlds":["com","io","co.uk"]}`},
		{false, `{"keyword":"abc","tlds":["com","io","co.uk"],"live":true}`},
	} {
		w := httptest.NewRecorder()
		req := previewRequest(tc.body)
		r.handlePreview(rdb, limiter, []string{"com", "io", "co.uk"}, tc.live)(w, req)
		rows := previewRows(t, w)
		if len(rows) != 3 || rows["abc.com"].Reason != "cache_miss" || rows["abc.io"].Reason != "cache_miss" ||
			rows["abc.co.uk"].Source != "cache" || rows["abc.co.uk"].CheckedAt != "2000-01-01T00:00:00.000Z" ||
			limiter.getVisitor(extractIP(req)).previewDomains.Tokens() != 6 {
			t.Fatalf("cache-only preview: %+v", rows)
		}
	}
}

func TestPreviewSharedBudgetAndOrigin(t *testing.T) {
	rdb := previewCache(t, nil, nil, previewHit)
	restoreRegistrationState(t)
	if err := configureRegistrationCatalog(registrarPriceConfig{
		Registrars: []registrarConfig{{ID: "one", Name: "One", Enabled: true, SearchURLTemplate: "https://one.example/{domain}"}},
	}); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		calls := 0
		r.whois = func(_ context.Context, domain, _ string, _ time.Duration) (string, error) {
			if domain != "abc.io" {
				t.Fatalf("queried extra domain %s", domain)
			}
			calls++
			return "Status: free", nil
		}
		preview := r.handlePreview(rdb, previewLimiter(), []string{"com", "io", "co.uk"}, true)
		handler := corsMiddleware(http.NewCrossOriginProtection().Handler(preview))
		send := func(ip, site string) *httptest.ResponseRecorder {
			req := previewRequest(`{"keyword":"abc","tlds":["io","com","co.uk"],"live":true}`)
			req.RemoteAddr = ip + ":1234"
			req.Header.Set("Sec-Fetch-Site", site)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("previews should not enable cross-origin reads")
			}
			return w
		}
		const ip = "192.0.2.1"
		if send(ip, "cross-site").Code != 403 {
			t.Fatal("expected a cross-origin rejection")
		}
		check := func(ip, reason string) {
			t.Helper()
			rows := previewRows(t, send(ip, "same-origin"))
			row := rows["abc.io"]
			if len(rows) != 3 || rows["abc.co.uk"].Status != "reserved" || rows["abc.com"].Reason != "batch_limit" ||
				row.Reason != reason || (reason == "" && (row.Source != "live" || row.Status != "available")) {
				t.Fatalf("unexpected preview: %+v", rows)
			}
		}
		for range 6 {
			check(ip, "")
		}
		check("192.0.2.2", "budget") // Process exhausted even with a fresh IP.
		time.Sleep(time.Second)
		check(ip, "budget") // The first visitor has not yet refilled.
		check("192.0.2.2", "")
		if calls != 7 {
			t.Fatalf("%d live lookups, want seven", calls)
		}
	})
}

func TestPreviewLiveWithoutRedisDoesNotRetry(t *testing.T) {
	r := localResolver(t)
	calls := 0
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		calls++
		return "", nil
	}
	w := httptest.NewRecorder()
	r.handlePreview(nil, previewLimiter(), []string{"com"}, true)(w,
		previewRequest(`{"keyword":"abc","tlds":["com"],"live":true}`))
	if row := previewRows(t, w)["abc.com"]; calls != 1 || row.Source != "live" || row.Status != "unknown" {
		t.Fatalf("empty WHOIS response: %+v after %d calls", row, calls)
	}
}

func TestPreviewCacheFailurePauses(t *testing.T) {
	r := localResolver(t)
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		t.Fatal("preview queried WHOIS during a cache failure")
		return "", nil
	}
	offline := true
	rdb := fakeCache(t, func(_ context.Context, cmd redis.Cmder) error {
		if offline {
			return errors.New("cache offline")
		}
		cmd.(*redis.SliceCmd).SetVal([]any{previewHit})
		return nil
	})
	limiter := previewLimiter()
	req := previewRequest(`{"keyword":"abc","tlds":["com","app"],"live":true}`)
	w := httptest.NewRecorder()
	handle := r.handlePreview(rdb, limiter, []string{"com", "app", "co.uk"}, true)
	handle(w, req)
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || limiter.getVisitor(extractIP(req)).previewDomains.Tokens() != 6 {
		t.Fatalf("cache failure should pause preview: %d %v", w.Code, w.Header())
	}
	offline = false
	w = httptest.NewRecorder()
	handle(w, previewRequest(`{"keyword":"abc","tlds":["co.uk"],"live":true}`))
	if w.Code != 200 || previewRows(t, w)["abc.co.uk"].Source != "cache" {
		t.Fatalf("cache recovery required a restart: %d %s", w.Code, w.Body.String())
	}
}

func TestPreviewBackoff(t *testing.T) {
	rdb := previewCache(t, nil, previewHit)
	for _, delay := range []time.Duration{5 * time.Second, 30 * time.Second} {
		synctest.Test(t, func(t *testing.T) {
			r := localResolver(t)
			calls := 0
			r.rdap = func(ctx context.Context, domain string, _ time.Duration) (DomainResult, error) {
				calls++
				if calls > 1 {
					return DomainResult{Domain: domain, Status: "registered"}, nil
				}
				if delay == 5*time.Second {
					<-ctx.Done()
					return DomainResult{}, ctx.Err()
				}
				return DomainResult{Domain: domain, Status: "unknown", NoRetry: true}, errors.New("RDAP HTTP 429")
			}
			handler := r.handlePreview(rdb, previewLimiter(), []string{"app", "co.uk"}, true)
			query := func() previewRow {
				w := httptest.NewRecorder()
				handler(w, previewRequest(`{"keyword":"abc","tlds":["app","co.uk"],"live":true}`))
				rows := previewRows(t, w)
				if rows["abc.co.uk"].Source != "cache" {
					t.Fatal("cooldown blocked cached results")
				}
				return rows["abc.app"]
			}
			first := query()
			time.Sleep(delay - time.Millisecond)
			if first.Status != "unknown" || query().Reason != "cooldown" || calls != 1 {
				t.Fatalf("expected one RDAP call followed by %s pause", delay)
			}
			time.Sleep(time.Millisecond)
			if query().Status != "registered" || calls != 2 {
				t.Fatal("preview did not recover after cooldown")
			}
		})
	}
}

func TestPreviewYieldsToManualSearchAndCancels(t *testing.T) {
	rdb := previewCache(t, nil, previewHit)
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		release := make(chan struct{})
		r.whois = func(ctx context.Context, domain, _ string, _ time.Duration) (string, error) {
			if domain == "abc.com" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			<-release
			return "Status: free", nil
		}
		handler := r.handlePreview(rdb, previewLimiter(), []string{"com", "co.uk"}, true)
		const body = `{"keyword":"abc","tlds":["com","co.uk"],"live":true}`
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := httptest.NewRecorder()
		go handler(w, previewRequest(body).WithContext(ctx))
		synctest.Wait()
		if rows := previewRows(t, w); len(rows) != 1 || rows["abc.co.uk"].Source != "cache" {
			t.Fatal("cache row waited for WHOIS")
		}
		checkBusy := func() {
			busy := httptest.NewRecorder()
			handler(busy, previewRequest(body))
			rows := previewRows(t, busy)
			if rows["abc.com"].Reason != "busy" || rows["abc.co.uk"].Source != "cache" {
				t.Fatalf("unexpected busy response: %+v", rows)
			}
		}
		checkBusy()
		manual := r.start(lookupKey{"manual.com", true})
		cancel()
		synctest.Wait()
		checkBusy()
		close(release)
		if result, ok := r.wait(t.Context(), manual); !ok || result.Status != "available" {
			t.Fatalf("manual lookup failed: %+v", result)
		}
		if len(r.queue.busy) != 0 || len(r.queue.waiting) != 0 {
			t.Fatal("canceled preview held a registry slot")
		}
	})
}
