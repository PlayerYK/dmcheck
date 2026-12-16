package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

const maxRegistryBytes = 1 << 20

// Never interpret a truncated reply as evidence that a domain is available.
func readRegistryResponse(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxRegistryBytes+1))
	if len(body) > maxRegistryBytes {
		return nil, errors.New("registry response exceeds 1 MiB")
	}
	return body, err
}

type DomainResult struct {
	Domain              string               `json:"domain"`
	Status              string               `json:"status"`
	CheckedAt           string               `json:"checked_at,omitempty"`
	NoRetry             bool                 `json:"no_retry,omitempty"`
	Registered          string               `json:"registered,omitempty"`
	Expires             string               `json:"expires,omitempty"`
	Updated             string               `json:"updated,omitempty"`
	Registrar           string               `json:"registrar,omitempty"`
	Nameservers         []string             `json:"nameservers,omitempty"`
	DomainStatus        []string             `json:"domain_status,omitempty"`
	RawWhois            string               `json:"raw_whois,omitempty"`
	RegistrationOptions []RegistrationOption `json:"registration_options,omitempty"`

	// Only an explicit upstream busy/limit signal warrants a site-wide
	// API pause. NoRetry can also mean an unsupported suffix or a proxy miss.
	upstreamLimited bool
}

func (r DomainResult) summary() DomainResult {
	return DomainResult{
		Domain: r.Domain, Status: r.Status, CheckedAt: r.CheckedAt, NoRetry: r.NoRetry,
		Registered: r.Registered, Expires: r.Expires,
	}
}

func checkedNow() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
}

var whoisServers = map[string]string{}

var DefaultTLDs []string

var whoisBusyPhrases = []string{
	"server is busy",
	"try again later",
	"query rate limit",
	"rate limited",
	"too many requests",
}

func whoisQuery(ctx context.Context, domain, server string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", server+":43")
	if err != nil {
		return "", err
	}
	defer conn.Close()

	// DialContext only watches cancellation until the connection opens.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	_, err = conn.Write([]byte(domain + "\r\n"))
	if err != nil {
		return "", err
	}

	buf, err := readRegistryResponse(conn)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

// Check a complete status line. Terms like "not found" also occur in
// contact fields and the registry's legal notices.
func whoisAvailable(line, domain string) bool {
	line = strings.TrimRight(strings.TrimLeft(line, "%# "), ". ")
	switch line {
	case "not found", "domain not found", "no data found", "no entries found",
		"no object found", "object does not exist", "no match",
		domain + " is available", "domain " + domain + " is available":
		return true
	}
	for _, prefix := range []string{"no match for ", "no entries found for ", "no data found for ", "no object found for ", "not found: "} {
		if name, ok := strings.CutPrefix(line, prefix); ok {
			return strings.Trim(name, " \"'") == domain
		}
	}
	return false
}

func parseWhoisRaw(domain, raw string) (DomainResult, string) {
	result := DomainResult{Domain: domain, Status: "unknown"}
	name := strings.ToLower(domain)
	var nameservers []string
	var referralServer string
	var hasDomainFields, matchedName, reserved, available bool

	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		ll := strings.ToLower(trimmed)
		busy := containsAny(ll, whoisBusyPhrases...)
		if busy || containsAny(ll, "tld is not supported", "access denied") {
			return DomainResult{Domain: domain, Status: "unknown", NoRetry: true, upstreamLimited: busy}, ""
		}
		switch {
		case strings.HasPrefix(ll, "domain name:"), strings.HasPrefix(ll, "domain:"), strings.HasPrefix(ll, "domain-name:"):
			value := strings.TrimSuffix(extractValue(ll), ".")
			if value != "" && value != name {
				return DomainResult{Domain: domain, Status: "unknown"}, ""
			}
			matchedName = matchedName || value == name
		case strings.HasPrefix(ll, "status:"), strings.HasPrefix(ll, "domain status:"):
			value := extractValue(trimmed)
			switch strings.ToLower(value) {
			case "free":
				available = true
			case "reserved":
				reserved = true
			default:
				if strings.HasPrefix(ll, "domain status:") && value != "" {
					hasDomainFields = true
					result.DomainStatus = append(result.DomainStatus, value)
				}
			}
		case containsAny(ll, "creation date:", "registration time:", "created:"):
			hasDomainFields = true
			if result.Registered == "" {
				result.Registered = normalizeDate(extractValue(trimmed))
			}
		case containsAny(ll, "registry expiry date:", "expiration date:", "expire date:", "expiry date:", "paid-till:"):
			hasDomainFields = true
			val := extractValue(trimmed)
			if len(val) >= 8 {
				result.Expires = normalizeDate(val)
			}
		case containsAny(ll, "updated date:", "last updated:"):
			if result.Updated == "" {
				result.Updated = normalizeDate(extractValue(trimmed))
			}
		case strings.Contains(ll, "registrar:") && result.Registrar == "":
			hasDomainFields = true
			result.Registrar = extractValue(trimmed)
		case containsAny(ll, "name server:", "nserver:"):
			ns := extractValue(trimmed)
			if ns != "" {
				nameservers = append(nameservers, ns)
			}
		case containsAny(ll, "registrar whois server:", "whois server:"):
			if referralServer == "" {
				referralServer = strings.ToLower(extractValue(trimmed))
			}
		case whoisAvailable(ll, name):
			available = true
		case strings.HasPrefix(ll, "domain reserved"), strings.HasPrefix(ll, "this domain is reserved"),
			strings.HasPrefix(ll, name+" is reserved"), strings.Contains(ll, "domain reserved by registry"),
			ll == "reserved":
			reserved = true
		}
	}

	// A banner or a long error message alone is not a registration record.
	switch {
	case reserved:
		result.Status = "reserved"
	case available && (hasDomainFields || len(nameservers) != 0):
		// Conflicting evidence needs RDAP confirmation.
		return DomainResult{Domain: domain, Status: "unknown"}, ""
	case available:
		result.Status = "available"
	case matchedName || hasDomainFields:
		result.Status = "registered"
	}

	if len(nameservers) > 0 {
		result.Nameservers = nameservers
	}
	return result, referralServer
}

func parseWhoisResponse(domain, raw string) DomainResult {
	result, _ := parseWhoisRaw(domain, raw)
	return result
}

func (r *DomainResult) missingInfo() bool {
	return r.Status == "registered" && (r.Registered == "" || r.Expires == "" || r.Registrar == "")
}

func mergeWhoisResults(base, ref *DomainResult) {
	if base.Registered == "" && ref.Registered != "" {
		base.Registered = ref.Registered
	}
	if base.Expires == "" && ref.Expires != "" {
		base.Expires = ref.Expires
	}
	if base.Updated == "" && ref.Updated != "" {
		base.Updated = ref.Updated
	}
	if base.Registrar == "" && ref.Registrar != "" {
		base.Registrar = ref.Registrar
	}
	if len(base.Nameservers) == 0 && len(ref.Nameservers) > 0 {
		base.Nameservers = ref.Nameservers
	}
	if len(base.DomainStatus) == 0 && len(ref.DomainStatus) > 0 {
		base.DomainStatus = ref.DomainStatus
	}
}

func containsAny(s string, substrs ...string) bool {
	for _, sub := range substrs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func extractValue(line string) string {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(line[idx+1:])
}

func normalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	formats := []string{
		time.RFC3339,
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
		"02/01/2006 15:04:05",
		"02/01/2006",
		"01/02/2006",
		"20060102",
		"2006.01.02",
		"02-Jan-2006",
		"January 02 2006",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return s
}
