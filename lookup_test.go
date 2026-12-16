package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWhoisEvidence(t *testing.T) {
	const record = "Domain Name: SAMPLE.NET\r\nCreation Date: 2001-01-01\r\n"
	for _, tt := range []struct{ name, raw, want string }{
		{"disclaimer", record + "The WHOIS service is available for your convenience.", "registered"},
		{"missing contact", record + "Registrar Abuse Contact Email: not found", "registered"},
		{"wrong object", "Domain Name: other.net\nCreation Date: 2001-01-01", "unknown"},
		{"empty", "", "unknown"},
		{"truncated banner", "This service provides public lookup information about domain registrations.", "unknown"},
		{"busy", "Status: free\nServer is busy, try again later.", "unknown"},
		{"rate limit", "Query rate limit: too many requests", "unknown"},
		{"reserved", "Domain reserved by registry for administrative purposes only", "reserved"},
		{"reserved status", record + "Status: reserved", "reserved"},
		{"copyright", "Copyright (c) Registry. All rights reserved.", "unknown"},
		{"no match", "No match for \"SAMPLE.NET\".\nAll rights reserved.", "available"},
		{"not found", "NOT FOUND\nAll rights reserved.", "available"},
		{"different miss", "No match for other.net", "unknown"},
		{"free", "Status: free", "available"},
		{"echo with free status", "Domain: sample.net\nStatus:    free", "available"},
		{"domain status free", "Domain Status: free", "available"},
		{"conflicting status", record + "Status: free", "unknown"},
		{"reserved disclaimer", record + "This WHOIS service is reserved for legitimate users.", "registered"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseWhoisResponse("sample.net", tt.raw); got.Status != tt.want {
				t.Errorf("status = %q, want %q", got.Status, tt.want)
			}
		})
	}
}

func localResolver(t testing.TB) *domainResolver {
	t.Helper()
	old := whoisServers
	whoisServers = map[string]string{"com": "shared", "net": "shared", "uk": "uk", "io": "io"}
	t.Cleanup(func() { whoisServers = old })
	r := newDomainResolver()
	r.queue.spacing = 0
	r.whois = func(ctx context.Context, domain, server string, timeout time.Duration) (string, error) {
		switch server {
		case "registrar":
			return "Domain Name: " + domain + "\nRegistrar: Example Registrar\nRegistry Expiry Date: 2031-02-03", nil
		case "io":
			return "Status: free", nil
		default:
			return "Domain Name: " + domain + "\nCreation Date: 2001-01-01\nRegistrar WHOIS Server: registrar", nil
		}
	}
	r.rdap = func(ctx context.Context, domain string, timeout time.Duration) (DomainResult, error) {
		t.Errorf("unexpected RDAP for %s", domain)
		return DomainResult{Domain: domain, Status: "unknown"}, errors.New("unexpected RDAP")
	}
	return r
}

func TestSummaryStreamsBeforeSlowLookup(t *testing.T) {
	r := localResolver(t)
	check := r.whois
	// .net has to start before .com on the same server. A blocked .com
	// must not hold back the .net event, nor should a registrar be called.
	slow := make(chan struct{})
	r.whois = func(ctx context.Context, domain, server string, timeout time.Duration) (string, error) {
		if server != "shared" {
			t.Errorf("unexpected referral to %s", server)
		}
		if domain == "example.com" {
			select {
			case <-slow:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		raw, err := check(ctx, domain, server, timeout)
		return raw + "\nRegistrar: Example\nName Server: ns.test\nDomain Status: active", err
	}
	srv := httptest.NewServer(r.handleSearch(nil))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 3 * time.Second
	resp, err := client.Get(srv.URL + "/api/search?keyword=Example&tlds=com,net,COM&stream=true&mode=summary&priority=.NET")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	for _, name := range []string{"example.net", "example.com"} {
		var row DomainResult
		if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), "data: ") ||
			json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &row) != nil ||
			row.Domain != name || row.Status != "registered" || row.Registered != "2001-01-01T00:00:00Z" ||
			row.RawWhois != "" || row.Registrar != "" || len(row.Nameservers) > 0 || len(row.DomainStatus) > 0 {
			t.Fatalf("expected summary for %s, got %q, error %v", name, scanner.Text(), scanner.Err())
		}
		if !scanner.Scan() || scanner.Text() != "" {
			t.Fatal("missing SSE event boundary")
		}
		if name == "example.net" {
			close(slow)
		}
	}
	for _, line := range []string{"event: done", "data: {}", ""} {
		if !scanner.Scan() || scanner.Text() != line {
			t.Fatalf("expected %q, got %q", line, scanner.Text())
		}
	}
	if scanner.Scan() || scanner.Err() != nil {
		t.Fatalf("unexpected data or error after done: %q %v", scanner.Text(), scanner.Err())
	}
}

func TestFullSearchAndDetails(t *testing.T) {
	r := localResolver(t)
	search := r.handleSearch(nil)
	get := func(handler http.HandlerFunc, url string) string {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", url, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", url, w.Code)
		}
		return w.Body.String()
	}
	const url = "/api/search?keyword=example&tlds=io,co.uk&priority=co.uk"
	var rows []DomainResult
	if err := json.Unmarshal([]byte(get(search, url)), &rows); err != nil || len(rows) != 2 || rows[0].Domain != "example.io" ||
		rows[1].Domain != "example.co.uk" || rows[1].Registrar != "Example Registrar" || rows[1].RawWhois != "" {
		t.Fatalf("JSON order or referral: %+v, %v", rows, err)
	}
	if err := json.Unmarshal([]byte(get(search, url+"&available=true")), &rows); err != nil || len(rows) != 1 || rows[0].Status != "available" {
		t.Fatalf("filter: %+v, %v", rows, err)
	}
	body := get(search, "/api/search?keyword=example.co.uk&stream=true")
	if !strings.Contains(body, "Example Registrar") || strings.Contains(body, "raw_whois") {
		t.Fatalf("legacy SSE: %s", body)
	}
	if !strings.Contains(get(r.handleWhois(nil), "/api/whois/example.co.uk"), "raw_whois") {
		t.Fatal("live lookup lost raw data")
	}
}

func TestSummaryFallsBackWhenEvidenceIsMissing(t *testing.T) {
	r := localResolver(t)
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		return "This server cannot currently answer this query. Try another day.", nil
	}
	r.rdap = func(_ context.Context, domain string, _ time.Duration) (DomainResult, error) {
		return DomainResult{Domain: domain, Status: "reserved"}, nil
	}
	w := httptest.NewRecorder()
	r.handleSearch(nil)(w, httptest.NewRequest("GET", "/api/search?keyword=example&tlds=com&mode=summary&priority=not-in-list", nil))
	var rows []DomainResult
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Domain != "example.com" || rows[0].Status != "reserved" {
		t.Fatalf("unexpected fallback %v %v", rows, err)
	}
}

func TestLookupSharingAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		r.whois = func(ctx context.Context, _ string, _ string, _ time.Duration) (string, error) {
			calls.Add(1)
			<-ctx.Done()
			return "", ctx.Err()
		}
		key := lookupKey{"example.com", true}
		first, other := r.start(key), r.start(key)
		detail := r.start(lookupKey{domain: key.domain})
		synctest.Wait()
		if first != other || first == detail || calls.Load() != 1 {
			t.Fatal("same-depth lookups should share work, details should queue separately")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		r.wait(ctx, first)
		r.wait(ctx, detail)
		synctest.Wait()
		if len(r.queue.waiting) != 0 || len(r.pending) != 1 || len(r.queue.busy) != 1 {
			t.Fatal("canceling one waiter must preserve the shared connection and release the queued detail")
		}
		r.wait(ctx, other)
		synctest.Wait()
		if len(r.pending) != 0 || len(r.queue.busy) != 0 || calls.Load() != 1 {
			t.Fatal("last cancellation did not release the shared query")
		}
	})
}

func TestBatchCancellationBoundsUpstreamWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		var calls atomic.Int32
		r.rdap = func(ctx context.Context, domain string, _ time.Duration) (DomainResult, error) {
			calls.Add(1)
			<-ctx.Done()
			return DomainResult{}, ctx.Err()
		}
		domains := make([]string, maxBatchLookups*2)
		for i := range domains {
			domains[i] = fmt.Sprintf("x%d.app", i)
		}
		ctx, cancel := context.WithCancel(t.Context())
		go r.search(ctx, nil, domains, "", true, func(int, DomainResult) error { t.Error("sent after cancel"); return nil })
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(r.pending) != 0 || calls.Load() != maxBatchLookups {
			t.Errorf("pending=%d, started=%d", len(r.pending), calls.Load())
		}
	})
}

func TestUnknownRetryHint(t *testing.T) {
	r := localResolver(t)
	r.whois = func(context.Context, string, string, time.Duration) (string, error) {
		return "Query rate limit exceeded", nil
	}
	r.rdap = func(_ context.Context, domain string, _ time.Duration) (DomainResult, error) {
		return DomainResult{Domain: domain, Status: "unknown"}, context.DeadlineExceeded
	}
	for _, tt := range []struct {
		domain           string
		summary, noRetry bool
	}{
		{"sample.com", true, true}, {"sample.app", true, false}, {"sample.com", false, false},
	} {
		call := r.start(lookupKey{tt.domain, tt.summary})
		got, ok := r.wait(t.Context(), call)
		if !ok || got.Status != "unknown" || got.NoRetry != tt.noRetry {
			t.Errorf("%+v returned %+v", tt, got)
		}
	}
}

func TestRegistrySpacingAndIndependentServers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := localResolver(t)
		r.queue.spacing = 100 * time.Millisecond
		q := &r.queue
		first := q.enqueue("common")
		second := q.enqueue("common")
		other := q.enqueue("other")
		<-first.ready
		start := time.Now()
		<-other.ready
		if elapsed := time.Since(start); elapsed != q.spacing {
			t.Fatalf("other started at %v", elapsed)
		}
		q.release(other)
		time.Sleep(q.spacing)
		select {
		case <-second.ready:
			t.Fatal("second query to busy server started early")
		default:
		}
		q.release(first)
		<-second.ready
		q.release(second)
	})
}
