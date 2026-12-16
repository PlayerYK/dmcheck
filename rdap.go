package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

type rdapResponse struct {
	LDHName         string       `json:"ldhName"`
	ObjectClassName string       `json:"objectClassName"`
	ErrorCode       int          `json:"errorCode"`
	Events          []rdapEvent  `json:"events"`
	Entities        []rdapEntity `json:"entities"`
	Nameservers     []rdapNS     `json:"nameservers"`
	Status          []string     `json:"status"`
}

type rdapEvent struct {
	EventAction string `json:"eventAction"`
	EventDate   string `json:"eventDate"`
}

type rdapEntity struct {
	Roles      []string    `json:"roles"`
	VcardArray interface{} `json:"vcardArray"`
}

type rdapNS struct {
	LdhName string `json:"ldhName"`
}

const rdapConcurrency = 5

type rdapClient struct {
	client   *http.Client
	slots    chan struct{}
	cooldown registryCooldown

	mu      sync.Mutex
	bases   map[string]string
	loading chan struct{}
	retryAt time.Time
}

func newRDAPClient(client *http.Client) *rdapClient {
	return &rdapClient{client: client, slots: make(chan struct{}, rdapConcurrency)}
}

var defaultRDAP = newRDAPClient(http.DefaultClient)

func registryTLD(domain string) string {
	return strings.ToLower(domain[strings.LastIndex(domain, ".")+1:])
}

// A successful bootstrap is immutable. If the caller loading it leaves,
// another waiter can take over. A genuine IANA failure gets a short cooldown.
func (c *rdapClient) base(ctx context.Context, tld string) string {
	for ctx.Err() == nil {
		c.mu.Lock()
		if c.bases != nil || time.Now().Before(c.retryAt) {
			base := c.bases[tld]
			c.mu.Unlock()
			return base
		}
		if wait := c.loading; wait != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return ""
			case <-wait:
				continue
			}
		}
		c.loading = make(chan struct{})
		c.mu.Unlock()

		bases := c.bootstrap(ctx)
		c.mu.Lock()
		c.bases = bases
		if bases == nil && ctx.Err() == nil {
			c.retryAt = time.Now().Add(time.Minute)
		}
		close(c.loading)
		c.loading = nil
		c.mu.Unlock()
		return bases[tld]
	}
	return ""
}

func (c *rdapClient) bootstrap(ctx context.Context) map[string]string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://data.iana.org/rdap/dns.json", nil)
	if err != nil {
		return nil
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var data struct {
		Services [][][]string `json:"services"`
	}
	body, err := readRegistryResponse(resp.Body)
	if err != nil || json.Unmarshal(body, &data) != nil {
		return nil
	}
	bases := make(map[string]string)
	for _, svc := range data.Services {
		if len(svc) < 2 || len(svc[1]) == 0 || svc[1][0] == "" {
			continue
		}
		base := strings.TrimRight(svc[1][0], "/") + "/"
		for _, tld := range svc[0] {
			bases[strings.ToLower(tld)] = base
		}
	}
	if len(bases) == 0 {
		return nil
	}
	return bases
}

func rdapQuery(ctx context.Context, domain string, timeout time.Duration) (DomainResult, error) {
	return defaultRDAP.query(ctx, domain, timeout)
}

func (c *rdapClient) query(ctx context.Context, domain string, timeout time.Duration) (DomainResult, error) {
	result := DomainResult{Domain: domain, Status: "unknown"}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return result, ctx.Err()
	}

	// Bootstrap is part of this lookup's network budget.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	base := c.base(ctx, registryTLD(domain))
	if err := ctx.Err(); err != nil {
		return result, err
	}
	authoritative := base != ""
	if !authoritative {
		base = "https://rdap.org/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"domain/"+domain, nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Accept", "application/rdap+json")
	host := strings.ToLower(req.URL.Hostname())
	if c.cooldown.paused(host) {
		result.NoRetry, result.upstreamLimited = true, true
		return result, nil
	}
	if !dispatchLookup(ctx) {
		return result, context.Canceled
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && !authoritative {
		result.NoRetry = true
		return result, nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		result.upstreamLimited = resp.StatusCode == http.StatusTooManyRequests
		if result.upstreamLimited {
			c.cooldown.pause(host)
		}
		result.NoRetry = resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout
		return result, fmt.Errorf("RDAP HTTP %d", resp.StatusCode)
	}

	body, err := readRegistryResponse(resp.Body)
	if err != nil {
		return result, err
	}
	var data rdapResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return result, err
	}
	if resp.StatusCode == http.StatusNotFound {
		// A proxy 404 or a broken endpoint is not a registry miss.
		if data.ErrorCode != http.StatusNotFound || data.LDHName != "" {
			return result, fmt.Errorf("invalid RDAP not-found response")
		}
		result.Status = "available"
		return result, nil
	}
	// Error pages and unrelated objects sometimes arrive with HTTP 200.
	if data.ErrorCode != 0 || (data.ObjectClassName != "" && !strings.EqualFold(data.ObjectClassName, "domain")) ||
		!strings.EqualFold(strings.TrimSuffix(data.LDHName, "."), domain) {
		return result, fmt.Errorf("RDAP response does not identify the requested domain")
	}

	result.Status = "registered"
	for _, s := range data.Status {
		if strings.Contains(strings.ToLower(s), "reserved") {
			result.Status = "reserved"
			break
		}
	}

	for _, event := range data.Events {
		switch event.EventAction {
		case "registration":
			result.Registered = normalizeDate(event.EventDate)
		case "expiration":
			result.Expires = normalizeDate(event.EventDate)
		case "last changed":
			result.Updated = normalizeDate(event.EventDate)
		}
	}

	for _, ns := range data.Nameservers {
		if ns.LdhName != "" {
			result.Nameservers = append(result.Nameservers, ns.LdhName)
		}
	}

	for _, ent := range data.Entities {
		for _, role := range ent.Roles {
			if role == "registrar" {
				result.Registrar = extractRegistrarFromVcard(ent.VcardArray)
			}
		}
	}

	if len(data.Status) > 0 {
		result.DomainStatus = data.Status
	}

	return result, nil
}

func extractRegistrarFromVcard(vcardArray interface{}) string {
	arr, ok := vcardArray.([]interface{})
	if !ok || len(arr) < 2 {
		return ""
	}
	fields, ok := arr[1].([]interface{})
	if !ok {
		return ""
	}
	for _, field := range fields {
		f, ok := field.([]interface{})
		if !ok || len(f) < 4 {
			continue
		}
		if name, ok := f[0].(string); ok && name == "fn" {
			if val, ok := f[3].(string); ok {
				return val
			}
		}
	}
	return ""
}
