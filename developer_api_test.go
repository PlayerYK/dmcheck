package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// Keep SQLite I/O out of synctest's virtual clock. The authentication
// integration test below uses an actual on-disk store.
type developerTestTokens map[string]int64

func (s developerTestTokens) authenticate(_ context.Context, secret string) (int64, error) {
	return s[secret], nil
}

func (s developerTestTokens) touch(context.Context, int64) error { return nil }

func developerConfig(tlds ...string) developerAPIConfig {
	return developerAPIConfig{Enabled: true, AdminKeySHA256: strings.Repeat("a", 64), TLDs: tlds}
}

func testDeveloperModes(t *testing.T, cfg developerAPIConfig, test func(*testing.T, developerAPIConfig)) {
	t.Helper()
	t.Run("allowlist", func(t *testing.T) { test(t, cfg) })
	cfg.TLDs = []string{"*"}
	cfg.BatchOnly = true
	t.Run("all-batch-only", func(t *testing.T) { test(t, cfg) })
}

func developerTestHandler(r *domainResolver, cfg developerAPIConfig) http.HandlerFunc {
	return r.developerHandler(cfg, developerTestTokens{"token-a": 1, "token-b": 2, "token-c": 3}, nil)
}

func developerRequestAs(secret, body string) *http.Request {
	req := httptest.NewRequest("POST", developerAPIPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+secret)
	return req
}

func developerRequest(body string) *http.Request {
	return developerRequestAs("token-a", body)
}

func developerResponseAs(handler http.HandlerFunc, secret, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler(w, developerRequestAs(secret, body))
	return w
}

func developerResponse(handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	return developerResponseAs(handler, "token-a", body)
}

func developerResults(t *testing.T, w *httptest.ResponseRecorder, count int) []developerResult {
	t.Helper()
	var response struct {
		Results []developerResult `json:"results"`
	}
	dec := json.NewDecoder(w.Body)
	dec.DisallowUnknownFields() // No registration options, raw records, etc.
	if err := dec.Decode(&response); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || len(response.Results) != count {
		t.Fatalf("unexpected API response: %d %+v %v", w.Code, response, err)
	}
	for i, row := range response.Results {
		_, err := time.Parse(time.RFC3339, row.CheckedAt)
		if row.Index != i || (row.Status == "unknown" && (row.CheckedAt != "" || row.Error == "")) ||
			(row.Status != "unknown" && (err != nil || row.Error != "")) {
			t.Fatalf("invalid result at index %d: %+v", i, row)
		}
	}
	return response.Results
}

type developerBeforeRead struct {
	io.ReadCloser
	once func()
}

func (b *developerBeforeRead) Read(p []byte) (int, error) {
	if b.once != nil {
		b.once()
		b.once = nil
	}
	return b.ReadCloser.Read(p)
}

func TestDeveloperAPIRequiresExplicitConfigAndToken(t *testing.T) {
	testDeveloperModes(t, developerConfig("com"), testDeveloperAuthentication)
}

func testDeveloperAuthentication(t *testing.T, cfg developerAPIConfig) {
	r := localResolver(t)
	const body = `{"domains":["a.com"]}`
	digest := fmt.Sprintf("%X", sha256.Sum256([]byte("admin-secret")))
	allowed := []string{"com"}
	store, err := openTokenStore(t.TempDir() + "/tokens.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, cfg := range []developerAPIConfig{
		{}, {Enabled: true}, {TLDs: allowed, AdminKeySHA256: digest},
		{TLDs: allowed, Enabled: true},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: "abcd"},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: strings.Repeat("z", 64)},
		{Enabled: true, AdminKeySHA256: digest},
		{TLDs: []string{"com", "*"}, Enabled: true, AdminKeySHA256: digest},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: digest, MaxBatch: 21},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: digest, MaxBatch: -1},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: digest, DomainsPerMinute: -1},
		{TLDs: allowed, Enabled: true, AdminKeySHA256: digest, DomainsPerMinute: 61},
	} {
		if cfg.enabled() || developerResponse(r.handleDeveloperAPI(cfg, store, nil), body).Code != 404 {
			t.Fatal("invalid configuration exposed a developer API")
		}
	}
	cfg.AdminKeySHA256 = digest
	if developerResponse(r.handleDeveloperAPI(cfg, nil, nil), body).Code != 404 {
		t.Fatal("missing store exposed a developer API")
	}
	handler := r.handleDeveloperAPI(cfg, store, nil)
	record, secret, err := store.create(t.Context(), "project", "request-id")
	if err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"", "Basic " + secret, "Bearer wrong", "Bearer admin-secret", "Bearer " + digest,
		"Bearer " + secret + " extra", "Bearer " + secret + ",Bearer wrong", "duplicate"} {
		req := developerRequest(body)
		req.URL.RawQuery = "token=" + secret
		req.Header.Set("Authorization", header)
		if header == "duplicate" {
			req.Header.Set("Authorization", "Bearer "+secret)
			req.Header.Add("Authorization", "Bearer "+secret)
		}
		w := httptest.NewRecorder()
		handler(w, req)
		if w.Code != 401 || w.Header().Get("WWW-Authenticate") != "Bearer" || w.Body.String() != "{\"error\":\"unauthorized\"}\n" {
			t.Errorf("unexpected authentication response: %d %s", w.Code, w.Body)
		}
	}
	if w := developerResponseAs(handler, secret, "{}"); w.Code != 400 {
		t.Fatal("bad request unexpectedly accepted")
	}
	if rows, err := store.list(t.Context()); err != nil || len(rows) != 1 || rows[0].LastUsedAt != nil {
		t.Fatal("bad request updated last use")
	}
	req := developerRequest(body)
	req.Header.Set("Authorization", "bearer "+secret)
	w := httptest.NewRecorder()
	handler(w, req)
	developerResults(t, w, 1)
	if rows, err := store.list(t.Context()); err != nil || len(rows) != 1 || rows[0].LastUsedAt == nil {
		t.Fatal("successful request did not update last use")
	}
	// Simulate a slow upload: revoke the Token after initial verification
	// but before admission. The conditional last-use update must fail.
	req = developerRequestAs(secret, body)
	req.Body = &developerBeforeRead{ReadCloser: req.Body, once: func() {
		if ok, err := store.revoke(t.Context(), record.ID); err != nil || !ok {
			t.Fatal("failed to revoke token")
		}
	}}
	w = httptest.NewRecorder()
	handler(w, req)
	if w.Code != 401 {
		t.Fatal("revocation during body upload did not block admission")
	}
	if w := developerResponseAs(handler, secret, body); w.Code != 401 {
		t.Fatal("revoked token still accepted")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if w := developerResponseAs(handler, secret, body); w.Code != 503 || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "sql") {
		t.Fatal("unavailable credentials store should fail closed")
	}
}

func TestDeveloperAPIEnvelope(t *testing.T) {
	testDeveloperModes(t, developerConfig("com"), testDeveloperEnvelope)
}

func testDeveloperEnvelope(t *testing.T, cfg developerAPIConfig) {
	r := localResolver(t)
	const body = `{"domains":["a.com"]}`
	for _, tc := range []struct {
		method, media, body string
		want                int
	}{
		{"GET", "application/json", body, 405},
		{"POST", "text/plain", body, 415},
		{"POST", "application/json", strings.Repeat(" ", 8193), 413},
		{"POST", "application/json", `{"domains":[]}`, 400},
		{"POST", "application/json", `{"domains":[null]}`, 400},
		{"POST", "application/json", `{"domains":["a.com",1]}`, 400},
		{"POST", "application/json", `{"domains":["a.com"],"domains":["b.com"]}`, 400},
		{"POST", "application/json", `{"domains":["a.com"],"raw":true}`, 400},
		{"POST", "application/json", body + "{}", 400},
		{"POST", "application/json", `{"domains":[` + strings.Repeat(`"a.com",`, 20) + `"a.com"]}`, 400},
	} {
		req := developerRequest(tc.body)
		req.Method = tc.method
		req.Header.Set("Content-Type", tc.media)
		w := httptest.NewRecorder()
		developerTestHandler(r, cfg)(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" || (w.Code == 405 && w.Header().Get("Allow") != "POST") {
			t.Errorf("got %d %s, want %d", w.Code, w.Body, tc.want)
		}
	}
	twenty := `{"domains":[` + strings.Repeat(`"a.com",`, 19) + `"a.com"]}`
	developerResults(t, developerResponse(developerTestHandler(r, cfg), twenty), 20)
	cfg.MaxBatch = 1
	if developerResponse(developerTestHandler(r, cfg), twenty).Code != 400 {
		t.Fatal("batch limit should apply before deduplication")
	}
}

func TestDeveloperAPIRejectsCrossSiteRequests(t *testing.T) {
	r := localResolver(t)
	api := developerTestHandler(r, developerConfig("com"))
	handler := corsMiddleware(http.NewCrossOriginProtection().Handler(api))
	req := developerRequest(`{"domains":["a.com"]}`)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected cross-site response %d %+v", w.Code, w.Header())
	}
}

func TestDeveloperAPIOrderDedupAndPartialFailure(t *testing.T) {
	r := localResolver(t)
	var calls atomic.Int32
	check := r.whois
	r.whois = func(ctx context.Context, domain, server string, timeout time.Duration) (string, error) {
		calls.Add(1)
		if domain == "empty.com" {
			return "", nil
		}
		return check(ctx, domain, server, timeout)
	}
	r.rdap = func(_ context.Context, domain string, _ time.Duration) (DomainResult, error) {
		calls.Add(1)
		if domain == "empty.com" {
			return DomainResult{Domain: domain, Status: "unknown"}, errors.New("no evidence")
		}
		if domain != "x.app" {
			t.Errorf("unexpected RDAP query for %q", domain)
		}
		return DomainResult{Domain: domain, Status: "reserved", RawWhois: "private", Registrar: "hidden"}, nil
	}
	handler := developerTestHandler(r, developerConfig("com", "io", "co.uk", "app"))
	const body = `{"domains":[" A.Com. ","invalid","a.com","www.a.com","x.co.uk","x.uk","empty.com","X.APP","x.io","K.com","a.com..",""]}`
	rows := developerResults(t, developerResponse(handler, body), 12)
	for i, want := range []string{"registered", "invalid_domain", "registered", "unsupported_suffix", "registered", "unsupported_suffix",
		"lookup_failed", "reserved", "available", "invalid_domain", "invalid_domain", "invalid_domain"} {
		if rows[i].Status != want && rows[i].Error != want {
			t.Errorf("row %d = %+v, want %s", i, rows[i], want)
		}
	}
	if rows[0].Domain != "a.com" || rows[2].Domain != "a.com" || rows[2].CheckedAt != rows[0].CheckedAt || calls.Load() != 7 {
		t.Fatalf("expected deduplication, one empty retry and fallback, got %d calls for %+v", calls.Load(), rows)
	}
}

func TestDeveloperAPIAllSuffixes(t *testing.T) {
	r := localResolver(t)
	var calls atomic.Int32
	client := newRDAPClient(&http.Client{Transport: rdapTransport(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch req.URL.String() {
		case "https://registry.test/domain/a.com.au":
			return rdapReply(200, `{"ldhName":"a.com.au"}`)
		case "https://rdap.org/domain/a.invalid":
			// A proxy miss without an authoritative registry cannot prove availability.
			return rdapReply(404, `{"errorCode":404}`)
		default:
			t.Errorf("unexpected RDAP request for %s", req.URL)
			return rdapReply(500, "")
		}
	})})
	client.bases = map[string]string{"au": "https://registry.test/"}
	r.rdap = client.query
	handler := developerTestHandler(r, developerConfig("*"))
	const body = `{"domains":[" A.COM.AU. ","a.com.au","a.co.uk","x.io","a.invalid","plain","a..uk","a.*","K.com","a.uk/","-x.com"]}`
	rows := developerResults(t, developerResponse(handler, body), 11)
	for i, want := range []string{"registered", "registered", "registered", "available", "lookup_failed",
		"invalid_domain", "invalid_domain", "invalid_domain", "invalid_domain", "invalid_domain", "invalid_domain"} {
		if rows[i].Status != want && rows[i].Error != want {
			t.Errorf("row %d = %+v, want %s", i, rows[i], want)
		}
	}
	if calls.Load() != 2 || rows[0].Domain != "a.com.au" || rows[0].CheckedAt != rows[1].CheckedAt {
		t.Fatal("wildcard mode must normalize and deduplicate names before lookup")
	}
}

func TestDeveloperAPIBatchOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := developerConfig("com")
		cfg.BatchOnly = true
		cfg.DomainsPerMinute = 1
		handler := developerTestHandler(localResolver(t), cfg)
		var names []string
		for i := range 20 {
			names = append(names, fmt.Sprintf(`"a%d.com"`, i))
		}
		body := `{"domains":[` + strings.Join(names, ",") + `]}`
		// The same Token can exceed both old burst limits without waiting.
		for range 4 {
			for _, row := range developerResults(t, developerResponse(handler, body), 20) {
				if row.Status != "registered" {
					t.Fatalf("unexpected result for full batch: %+v", row)
				}
			}
		}
		row := developerResults(t, developerResponse(handler, `{"domains":["a.io"]}`), 1)[0]
		if row.Error != "unsupported_suffix" {
			t.Fatal("disabling Token quotas must not expand a suffix allowlist")
		}
	})
}

func TestDeveloperAPIBatchOnlyUploadCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := developerConfig("*")
		cfg.BatchOnly = true
		handler := developerTestHandler(localResolver(t), cfg)
		release := make(chan struct{})
		var waiting [32]*httptest.ResponseRecorder
		for i := range waiting {
			req := developerRequest(`{"domains":["invalid"]}`)
			req.Body = &developerBeforeRead{ReadCloser: req.Body, once: func() { <-release }}
			waiting[i] = httptest.NewRecorder()
			go handler(waiting[i], req)
		}
		synctest.Wait()
		w := developerResponse(handler, `{"domains":["a.com"]}`)
		close(release)
		synctest.Wait()
		if w.Code != 503 || w.Header().Get("Retry-After") != "2" {
			t.Fatalf("expected site-wide HTTP capacity response, got %d %v", w.Code, w.Header())
		}
		for _, w := range waiting {
			developerResults(t, w, 1)
		}
	})
}

func TestDeveloperAPIBudgets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		cfg := developerConfig("com")
		cfg.MaxBatch, cfg.DomainsPerMinute = 3, 6
		handler := developerTestHandler(r, cfg)
		check := func(body string, status int, retry string) {
			t.Helper()
			w := developerResponse(handler, body)
			if w.Code != status || w.Header().Get("Retry-After") != retry {
				t.Fatalf("got %d %v, expected %d retry %q", w.Code, w.Header(), status, retry)
			}
		}
		const single = `{"domains":["a.com"]}`
		check(`{"domains":["a.com","A.COM","x.net"]}`, 200, "")
		check(`{"domains":["a.com","b.com"]}`, 200, "")
		check(single, 429, "10") // domain budget
		check(single, 429, "2")  // request budget
		developerResults(t, developerResponseAs(handler, "token-b", single), 1)
		time.Sleep(10 * time.Second)
		check(single, 200, "")
	})
}

func TestDeveloperAPIBacksOffWithoutRetry(t *testing.T) {
	testDeveloperModes(t, developerConfig("app"), testDeveloperBackoff)
}

func testDeveloperBackoff(t *testing.T, cfg developerAPIConfig) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		client := newRDAPClient(&http.Client{Transport: rdapTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Hostname() == "other.test" {
				return rdapReply(404, `{"errorCode":404}`)
			}
			calls.Add(1)
			return rdapReply(429, "")
		})})
		client.bases = map[string]string{"app": "https://limited.test/", "dev": "https://limited.test/dev/", "xyz": "https://other.test/"}
		r.rdap = client.query
		if !allDeveloperSuffixes(cfg.TLDs) {
			cfg.TLDs = append(cfg.TLDs, "dev", "xyz", "com")
		}
		handler := developerTestHandler(r, cfg)
		const body = `{"domains":["a.app","b.app"]}`
		rows := developerResults(t, developerResponse(handler, body), 2)
		if rows[0].Error != "upstream_limited" || rows[1].Error != "upstream_limited" || calls.Load() != 1 {
			t.Fatalf("unexpected pause: %+v, %d calls", rows, calls.Load())
		}
		rows = developerResults(t, developerResponseAs(handler, "token-b", `{"domains":["c.dev","a.xyz","b.com"]}`), 3)
		if rows[0].Error != "upstream_limited" || rows[1].Status != "available" || rows[2].Status != "registered" || calls.Load() != 1 {
			t.Fatalf("only the affected RDAP host should pause: %+v", rows)
		}
		time.Sleep(30 * time.Second)
		developerResults(t, developerResponse(handler, body), 2)
		if calls.Load() != 2 {
			t.Fatalf("expected one new RDAP call, got %d total", calls.Load())
		}
	})
}

func TestDeveloperAPITimeoutAndConcurrency(t *testing.T) {
	testDeveloperModes(t, developerConfig("com", "io", "co.uk"), testDeveloperTimeout)
}

func testDeveloperTimeout(t *testing.T, cfg developerAPIConfig) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		r.whois = func(ctx context.Context, domain, _ string, _ time.Duration) (string, error) {
			if domain == "ready.com" {
				return "Status: free", nil
			}
			calls.Add(1)
			<-ctx.Done()
			return "", ctx.Err()
		}
		handler := developerTestHandler(r, cfg)
		const body = `{"domains":["ready.com","a.com","b.com","c.com","d.com","e.com","f.io","g.co.uk"]}`
		start := time.Now()
		w := httptest.NewRecorder()
		go handler(w, developerRequest(body))
		synctest.Wait()
		if calls.Load() != 3 {
			t.Error("expected one simultaneous check per independent WHOIS server")
		}
		time.Sleep(developerBatchTimeout)
		synctest.Wait()
		rows := developerResults(t, w, 8)
		if rows[0].Status != "available" || calls.Load() != 3 || time.Since(start) != developerBatchTimeout || len(r.queue.busy) != 0 {
			t.Fatal("timeout lost completed results or leaked a registry slot")
		}
		for _, row := range rows[1:] {
			if row.Error != "timeout" {
				t.Fatalf("unfinished row: %+v", row)
			}
		}
	})
}

func TestDeveloperAPIConcurrentTokensAndCapacity(t *testing.T) {
	testDeveloperModes(t, developerConfig("app"), testDeveloperCapacity)
}

func testDeveloperCapacity(t *testing.T, cfg developerAPIConfig) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		release := make(chan struct{})
		var calls atomic.Int32
		r.rdap = func(ctx context.Context, name string, _ time.Duration) (DomainResult, error) {
			calls.Add(1)
			select {
			case <-release:
				return DomainResult{Domain: name, Status: "available"}, nil
			case <-ctx.Done():
				return DomainResult{}, ctx.Err()
			}
		}
		cfg.MaxBatch, cfg.DomainsPerMinute = 3, 1
		handler := developerTestHandler(r, cfg)
		const single = `{"domains":["a.app"]}`
		const full = `{"domains":["a.app","b.app","c.app"]}`
		var waiting []*httptest.ResponseRecorder
		tokens := []string{"token-a", "token-a", "token-a", "token-b"}
		if cfg.BatchOnly {
			tokens[3] = "token-a"
		}
		for _, token := range tokens {
			w := httptest.NewRecorder()
			waiting = append(waiting, w)
			go handler(w, developerRequestAs(token, single))
		}
		synctest.Wait()
		if calls.Load() != 1 {
			t.Errorf("concurrent batches for identical names should share one lookup, got %d", calls.Load())
		}
		if cfg.BatchOnly {
			if w := developerResponse(handler, single); w.Code != 503 || w.Header().Get("Retry-After") != "5" {
				t.Fatal("only site capacity should reject the fifth request")
			}
		} else if w := developerResponse(handler, single); w.Code != 429 {
			t.Fatal("expected A's fourth request to hit its own quota")
		}
		if w := developerResponseAs(handler, "token-c", full); w.Code != 503 || w.Header().Get("Retry-After") != "5" {
			t.Fatal("a fifth batch should encounter temporary overload")
		}
		close(release)
		synctest.Wait()
		for _, w := range waiting {
			developerResults(t, w, 1)
		}
		// The refused batch must leave all three domains available.
		developerResults(t, developerResponseAs(handler, "token-c", full), 3)
	})
}

func TestDeveloperAPIYieldsToManual(t *testing.T) {
	testDeveloperModes(t, developerConfig("com"), testDeveloperManualPriority)
}

func testDeveloperManualPriority(t *testing.T, cfg developerAPIConfig) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		firstRelease, manualRelease := make(chan struct{}), make(chan struct{})
		var order []string
		r.whois = func(_ context.Context, domain, _ string, _ time.Duration) (string, error) {
			order = append(order, domain)
			switch domain {
			case "first.com":
				<-firstRelease
			case "manual.com":
				<-manualRelease
			}
			return "Status: free", nil
		}
		handler := developerTestHandler(r, cfg)
		first, second, third := httptest.NewRecorder(), httptest.NewRecorder(), httptest.NewRecorder()
		go handler(first, developerRequest(`{"domains":["first.com"]}`))
		synctest.Wait()
		go handler(second, developerRequestAs("token-b", `{"domains":["second.com"]}`))
		synctest.Wait()
		manual := r.start(lookupKey{"manual.com", true})
		const thirdBody = `{"domains":["third.com"]}`
		if w := developerResponseAs(handler, "token-c", thirdBody); w.Code != 503 || w.Header().Get("Retry-After") != "5" {
			t.Fatal("manual search should lower new API admissions to two batches")
		}
		close(firstRelease)
		synctest.Wait()
		developerResults(t, first, 1)
		if strings.Join(order, ",") != "first.com,manual.com" {
			t.Fatalf("manual request did not jump ahead of waiting API work: %v", order)
		}
		go handler(third, developerRequestAs("token-c", thirdBody))
		synctest.Wait()
		if len(r.queue.waiting) != 2 {
			t.Fatal("one web visitor should still leave room for two API batches")
		}
		close(manualRelease)
		if _, ok := r.wait(t.Context(), manual); !ok {
			t.Fatal("manual search failed")
		}
		synctest.Wait()
		developerResults(t, second, 1)
		developerResults(t, third, 1)
	})
}

func TestDeveloperAPICancelAndReservations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		r.whois = func(ctx context.Context, domain, _ string, _ time.Duration) (string, error) {
			calls.Add(1)
			if domain == "cancel.com" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "Status: free", nil
		}
		cfg := developerConfig("com")
		cfg.MaxBatch, cfg.DomainsPerMinute = 2, 1
		handler := developerTestHandler(r, cfg)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first, second := httptest.NewRecorder(), httptest.NewRecorder()
		go handler(first, developerRequest(`{"domains":["cancel.com","second.com"]}`).WithContext(ctx))
		synctest.Wait()
		const full = `{"domains":["a.com","b.com"]}`
		const single = `{"domains":["a.com"]}`
		go handler(second, developerRequestAs("token-b", full).WithContext(ctx))
		synctest.Wait()
		if w := developerResponseAs(handler, "token-b", single); w.Code != 429 {
			t.Fatal("concurrent batches overbooked a Token's remaining budget")
		}
		cancel()
		synctest.Wait()
		if calls.Load() != 1 || len(r.queue.waiting) != 0 || len(r.queue.busy) != 0 {
			t.Fatal("canceled API batches left work behind")
		}
		for _, w := range []*httptest.ResponseRecorder{first, second} {
			for _, row := range developerResults(t, w, 2) {
				if row.Error != "timeout" {
					t.Fatalf("unexpected canceled result: %+v", row)
				}
			}
		}
		// No work started for B. Only A's first domain was dispatched.
		developerResults(t, developerResponseAs(handler, "token-b", full), 2)
		developerResults(t, developerResponse(handler, single), 1)
		if w := developerResponse(handler, single); w.Code != 429 || w.Header().Get("Retry-After") != "60" {
			t.Fatal("only dispatched domains should count against the quota")
		}
	})
}

func TestDeveloperAPIBudgetCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := developerConfig("com")
		cfg.MaxBatch, cfg.DomainsPerMinute = 2, 1
		limits := &developerLimits{budgets: make(map[int64]*developerBudget)}
		used := limits.request(1, cfg)
		batch, _, _ := limits.admit(used, 2, false)
		batch.startLookup()
		batch.startLookup()
		batch.finish()
		limits.finishRequest(used)
		slow := limits.request(2, cfg)
		time.Sleep(time.Minute)
		limits.finishRequest(limits.request(3, cfg))
		if limits.budgets[1] != used || limits.budgets[2] != slow {
			t.Fatal("sweeping must preserve partially replenished or active budgets")
		}
		time.Sleep(time.Minute)
		limits.finishRequest(slow)
		limits.finishRequest(limits.request(4, cfg))
		if len(limits.budgets) != 1 || limits.budgets[4] == nil {
			t.Fatal("inactive fully replenished budgets were not reclaimed")
		}
	})
}

func TestDeveloperAPIUpstreamSignals(t *testing.T) {
	r := localResolver(t)
	var whoisCalls atomic.Int32
	r.whois = func(_ context.Context, domain, server string, _ time.Duration) (string, error) {
		if server == "shared" {
			whoisCalls.Add(1)
			return "Query rate limit: too many requests", nil
		}
		return "Status: free", nil
	}
	client := newRDAPClient(&http.Client{Transport: rdapTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "rdap.org":
			return rdapReply(404, "")
		case "denied.test":
			return rdapReply(403, "")
		case "working.test":
			return rdapReply(200, `{"ldhName":"b.net"}`)
		default:
			t.Errorf("unexpected RDAP server %s", req.URL.Hostname())
			return rdapReply(500, "")
		}
	})})
	client.bases = map[string]string{"app": "https://denied.test/", "net": "https://working.test/"}
	r.rdap = client.query
	handler := developerTestHandler(r, developerConfig("*"))
	body := `{"domains":["a.com","b.net","c.io","d.app","proxy.unknown"]}`
	for _, token := range []string{"token-a", "token-b"} {
		rows := developerResults(t, developerResponseAs(handler, token, body), 5)
		if rows[0].Error != "upstream_limited" || rows[1].Status != "registered" || rows[2].Status != "available" ||
			rows[3].Error != "lookup_failed" || rows[4].Error != "lookup_failed" {
			t.Fatalf("WHOIS backoff must not block RDAP or unrelated hosts: %+v", rows)
		}
	}
	if whoisCalls.Load() != 1 {
		t.Fatalf("expected one call to the shared WHOIS server, got %d", whoisCalls.Load())
	}
}
