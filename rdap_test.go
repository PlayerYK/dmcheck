package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type rdapTransport func(*http.Request) (*http.Response, error)

func (f rdapTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rdapReply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

const rdapBootstrapFixture = `{"services":[[["UK","app"],["https://registry.test/rdap"]]]}`

func TestRDAPDomainResponse(t *testing.T) {
	const registered = `{
		"objectClassName":"domain",
		"ldhName":"EXAMPLE.CO.UK.",
		"events":[{"eventAction":"registration","eventDate":"2004-01-02"}],
		"nameservers":[{"ldhName":"ns.example.org"}],
		"entities":[{"roles":["registrar"],"vcardArray":["vcard",[["fn",{},"text","Example Registrar"]]]}]
	}`
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"registered", 200, registered, "registered"},
		{"reserved", 200, `{"ldhName":"example.co.uk","status":["reserved"]}`, "reserved"},
		{"registry miss", 404, `{"errorCode":404}`, "available"},
		{"proxy error", 404, "<html>Not found</html>", "unknown"},
		{"empty miss", 404, "", "unknown"},
		{"unrelated miss", 404, `{"errorCode":404,"ldhName":"other.uk"}`, "unknown"},
		{"mismatched code", 404, `{"errorCode":429}`, "unknown"},
		{"rate limit", 429, "", "unknown"},
		{"empty", 200, `{}`, "unknown"},
		{"truncated", 200, `{"ldhName":"example.co.uk"`, "unknown"},
		{"wrong domain", 200, `{"ldhName":"other.co.uk"}`, "unknown"},
		{"wrong type", 200, `{"objectClassName":"nameserver","ldhName":"example.co.uk"}`, "unknown"},
		{"error", 200, `{"errorCode":404,"ldhName":"example.co.uk"}`, "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := newRDAPClient(&http.Client{Transport: rdapTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "data.iana.org" {
					return rdapReply(200, rdapBootstrapFixture)
				}
				if r.URL.String() != "https://registry.test/rdap/domain/example.co.uk" || r.Header.Get("Accept") != "application/rdap+json" {
					t.Fatalf("unexpected request %v", r)
				}
				return rdapReply(tt.status, tt.body)
			})})
			got, err := client.query(t.Context(), "example.co.uk", time.Second)
			if (err != nil) != (tt.want == "unknown") || got.Status != tt.want || got.Domain != "example.co.uk" {
				t.Fatalf("got %+v, %v; want %s", got, err, tt.want)
			}
			if tt.want == "registered" && (got.Registered != "2004-01-02T00:00:00Z" || got.Registrar != "Example Registrar" || len(got.Nameservers) != 1) {
				t.Fatalf("lost details: %+v", got)
			}
		})
	}
}

func TestRDAPBootstrapRetryAndFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		client := newRDAPClient(&http.Client{Transport: rdapTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "data.iana.org" {
				attempts++
				if attempts == 1 {
					return rdapReply(503, "")
				}
				return rdapReply(200, rdapBootstrapFixture)
			}
			return rdapReply(404, `{"errorCode":404}`)
		})})
		check := func(domain, want string, tries int) {
			t.Helper()
			got, err := client.query(t.Context(), domain, time.Second)
			if err != nil || got.Status != want || attempts != tries {
				t.Fatalf("got %v, %v after %d bootstrap requests, want %q after %d", got, err, attempts, want, tries)
			}
		}
		check("example.app", "unknown", 1)
		check("example.app", "unknown", 1)
		time.Sleep(time.Minute)
		check("example.app", "available", 2)
		check("example.invalid", "unknown", 2)
	})
}

func TestRDAPCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newRDAPClient(&http.Client{Transport: rdapTransport(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})})
		// The first request loads bootstrap. Four requests wait for that
		// load, and the sixth waits for an RDAP slot.
		ctx, cancel := context.WithCancel(t.Context())
		for range 6 {
			go func() {
				got, err := client.query(ctx, "example.app", time.Second)
				if !errors.Is(err, context.Canceled) || got.Status != "unknown" {
					t.Errorf("got %+v, %v; want cancellation", got, err)
				}
			}()
		}
		synctest.Wait()
		if n := len(client.slots); n != 5 {
			t.Fatalf("occupied slots = %d, want 5", n)
		}
		cancel()
		synctest.Wait()
		if len(client.slots) != 0 || client.loading != nil || !client.retryAt.IsZero() {
			t.Fatal("cancellation leaked a slot or poisoned bootstrap")
		}

		client.bases = map[string]string{"app": "https://registry.test/"}
		got, err := client.query(t.Context(), "example.app", time.Second)
		if !errors.Is(err, context.DeadlineExceeded) || got.Status != "unknown" || len(client.slots) != 0 {
			t.Fatalf("domain request did not stop on timeout: %+v, %v", got, err)
		}
	})
}
