package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// BenchmarkSearch measures uncached resolver callbacks, without HTTP or Redis.
// Keep the real WHOIS scheduler. Simulate 45 ms registry replies, 360 ms
// registrar referrals, a .org timeout after 150 ms and 90 ms RDAP replies.
func BenchmarkSearch(b *testing.B) {
	servers, tlds := whoisServers, DefaultTLDs
	b.Cleanup(func() { whoisServers, DefaultTLDs = servers, tlds })
	loadWhoisServers()
	loadDefaultTLDs()
	domains := make([]string, len(DefaultTLDs))
	for i, tld := range DefaultTLDs {
		domains[i] = "sample." + tld
	}

	for _, tc := range []struct {
		name     string
		summary  bool
		priority string
	}{
		{"full", false, ""},
		{"summary", true, ""},
		{"summary_priority", true, "sample.net"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var calls atomic.Int64
			var first, target, batch time.Duration
			for b.Loop() {
				// Each batch starts with an idle scheduler.
				r := newDomainResolver()
				r.whois = func(_ context.Context, domain, server string, _ time.Duration) (string, error) {
					calls.Add(1)
					if strings.HasPrefix(server, "ref-") {
						time.Sleep(360 * time.Millisecond)
						return "Domain Name: " + domain + "\nName Server: ns.example.test", nil
					}
					if domain == "sample.org" {
						time.Sleep(150 * time.Millisecond)
						return "", context.DeadlineExceeded
					}
					time.Sleep(45 * time.Millisecond)
					switch domain {
					case "sample.ai":
						return "Status: reserved", nil
					case "sample.io", "sample.tv":
						return "Status: free", nil
					case "sample.xyz":
						return "Query rate limit: too many requests", nil
					}
					return "Domain Name: " + domain + "\nCreation Date: 2020-04-05\nRegistry Expiry Date: 2031-04-05\n" +
						"Registrar: Example\nRegistrar WHOIS Server: ref-" + domain + ".test", nil
				}
				r.rdap = func(_ context.Context, domain string, _ time.Duration) (DomainResult, error) {
					calls.Add(1)
					time.Sleep(90 * time.Millisecond)
					if domain == "sample.xyz" {
						return DomainResult{Domain: domain, Status: "unknown", NoRetry: true}, nil
					}
					return DomainResult{Domain: domain, Status: "registered", Registered: "2020-04-05T00:00:00Z"}, nil
				}

				start := time.Now()
				var firstRow, netRow time.Duration
				rows := 0
				ok := r.search(b.Context(), nil, domains, tc.priority, tc.summary, func(_ int, result DomainResult) error {
					rows++
					elapsed := time.Since(start)
					if firstRow == 0 && result.Status != "unknown" {
						firstRow = elapsed
					}
					if result.Domain == "sample.net" && result.Status == "registered" {
						netRow = elapsed
					}
					return nil
				})
				batch += time.Since(start)
				if !ok || rows != len(domains) || firstRow == 0 || netRow == 0 {
					b.Fatalf("incomplete batch: %d rows, first %v, .net %v", rows, firstRow, netRow)
				}
				first += firstRow
				target += netRow
			}
			ms := float64(time.Millisecond) * float64(b.N)
			b.ReportMetric(float64(first)/ms, "first-ms/op")
			b.ReportMetric(float64(target)/ms, "net-ms/op")
			b.ReportMetric(float64(batch)/ms, "batch-ms/op")
			b.ReportMetric(float64(calls.Load())/float64(b.N), "upstream/op")
		})
	}
}
