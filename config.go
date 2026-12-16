package main

import (
	"embed"
	"encoding/json"
	"log"
	"net/mail"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

//go:embed config/*
var configFiles embed.FS

type runtimeConfig struct {
	Port                   string
	RedisAddr              string
	RateLimit              rate.Limit
	RateBurst              int
	AvailableCacheTTL      time.Duration
	RegisteredCacheTTL     time.Duration
	RegistrarPricesEnabled bool
	InstantTLDs            []string
	InstantLive            bool
	DeveloperAPI           developerAPIConfig
	GAID                   string
	SiteURL                string
	AppVersion             string
}

var AppConfig = defaultRuntimeConfig()

func defaultRuntimeConfig() runtimeConfig {
	return runtimeConfig{
		Port:               "3300",
		RedisAddr:          "localhost:6379",
		RateLimit:          rate.Limit(2),
		RateBurst:          5,
		RegisteredCacheTTL: 90 * 24 * time.Hour,
		SiteURL:            "https://dmcheck.app",
	}
}

func loadConfig() {
	AppConfig = loadEnvConfig()
	loadWhoisServers()
	loadDefaultTLDs()
	loadRegistrarPrices()
}

func loadWhoisServers() {
	data, err := readConfigFile("config/whois-servers.json")
	if err != nil {
		log.Printf("Using embedded whois-servers.json: %v", err)
		data, err = configFiles.ReadFile("config/whois-servers.json")
		if err != nil {
			log.Fatalf("Cannot read embedded whois-servers.json: %v", err)
		}
	}
	var servers map[string]string
	if err := json.Unmarshal(data, &servers); err != nil {
		log.Fatalf("Invalid whois-servers.json: %v", err)
	}
	whoisServers = servers
	log.Printf("Loaded %d WHOIS servers", len(whoisServers))
}

func loadDefaultTLDs() {
	data, err := readConfigFile("config/default-tlds.json")
	if err != nil {
		log.Printf("Using embedded default-tlds.json: %v", err)
		data, err = configFiles.ReadFile("config/default-tlds.json")
		if err != nil {
			log.Fatalf("Cannot read embedded default-tlds.json: %v", err)
		}
	}
	var tlds []string
	if err := json.Unmarshal(data, &tlds); err != nil {
		log.Fatalf("Invalid default-tlds.json: %v", err)
	}
	DefaultTLDs = tlds
	log.Printf("Loaded %d default TLDs", len(DefaultTLDs))
}

func loadEnvConfig() runtimeConfig {
	cfg := defaultRuntimeConfig()
	cfg.Port = envString("PORT", cfg.Port)
	cfg.RedisAddr = envStringAllowEmpty("REDIS_ADDR", cfg.RedisAddr)
	cfg.RateLimit = rate.Limit(envFloat("RATE_LIMIT", float64(cfg.RateLimit)))
	cfg.RateBurst = envInt("RATE_BURST", cfg.RateBurst)
	cfg.AvailableCacheTTL = envDuration("CACHE_TTL", cfg.AvailableCacheTTL)
	cfg.AvailableCacheTTL = envDuration("AVAILABLE_CACHE_TTL", cfg.AvailableCacheTTL)
	cfg.RegisteredCacheTTL = envDuration("REGISTERED_CACHE_TTL", cfg.RegisteredCacheTTL)
	cfg.RegistrarPricesEnabled = envBool("REGISTRAR_PRICES_ENABLED", cfg.RegistrarPricesEnabled)
	cfg.InstantLive = envBool("INSTANT_LIVE", false)
	cfg.InstantTLDs = envSuffixes("INSTANT_TLDS")
	cfg.DeveloperAPI = developerAPIConfig{
		TLDs:           envSuffixes("API_TLDS"),
		Enabled:        envBool("API_ENABLED", false),
		BatchOnly:      envBool("API_BATCH_ONLY", false),
		PrivateBeta:    envBool("API_PRIVATE_BETA", false),
		AdminKeySHA256: strings.TrimSpace(os.Getenv("API_ADMIN_KEY_SHA256")),
		DBPath:         envString("API_DB_PATH", "data/dmcheck-tokens.sqlite"),
		Contact:        apiContact(strings.TrimSpace(os.Getenv("API_CONTACT"))),
		MaxBatch:       apiLimit("API_MAX_BATCH", developerMaxBatch),
	}
	if !cfg.DeveloperAPI.BatchOnly {
		cfg.DeveloperAPI.DomainsPerMinute = apiLimit("API_DOMAINS_PER_MINUTE", developerMaxPerMin)
	}
	if os.Getenv("API_TOKEN_SHA256") != "" || os.Getenv("API_ANONYMOUS") != "" {
		log.Print("Ignoring obsolete API_TOKEN_SHA256 and API_ANONYMOUS. To enable the API, configure a new admin key and issue new tokens.")
	}
	cfg.GAID = envString("GA_ID", cfg.GAID)
	cfg.SiteURL = strings.TrimRight(envString("SITE_URL", cfg.SiteURL), "/")
	cfg.AppVersion = envString("APP_VERSION", cfg.AppVersion)
	return cfg
}

// Private beta changes the public copy only. It never grants API access.
func (cfg runtimeConfig) apiPrivateBeta() bool {
	return cfg.DeveloperAPI.PrivateBeta && cfg.DeveloperAPI.enabled()
}

// Allow a single email address or a private contact page, never HTML or mail headers.
func apiContact(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err == nil && u.User == nil {
		if u.Scheme == "https" && u.Hostname() != "" && !strings.ContainsAny(raw, " \\") {
			return u.String()
		}
		if u.Scheme == "mailto" && u.Opaque != "" && !strings.ContainsAny(raw, "?#%") {
			if address, err := mail.ParseAddress(u.Opaque); err == nil && address.Address == u.Opaque {
				return u.String()
			}
		}
	}
	log.Print("Invalid API_CONTACT. Use mailto:address or an HTTPS link. Hiding the contact link.")
	return ""
}

// A typo in an operator's custom cap must not open a higher default quota.
func apiLimit(key string, maximum int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return maximum
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maximum {
		log.Printf("Invalid %s: expected 1..%d, disabling developer API", key, maximum)
		return -1
	}
	return n
}

func envSuffixes(key string) []string {
	raw := os.Getenv(key)
	// Only an explicit, standalone wildcard opens all developer suffixes.
	// Ignore it in mixed lists and in preview settings as before.
	if key == "API_TLDS" && strings.TrimSpace(raw) == "*" {
		return []string{"*"}
	}
	var allowed []string
	for _, entry := range strings.Split(raw, ",") {
		suffix := strings.TrimPrefix(normalizeDomain(entry), ".")
		if isValidDomainSuffix(suffix) && !slices.Contains(allowed, suffix) {
			allowed = append(allowed, suffix)
		}
	}
	return allowed
}

// Advertise the exact data path to the browser. A cache outage must never
// send unfinished names to a registry when the operator expected cache hits.
func (cfg runtimeConfig) instantMode() string {
	if len(cfg.InstantTLDs) == 0 {
		return "off"
	}
	if cfg.InstantLive {
		return "live"
	}
	if cfg.RedisAddr == "" {
		return "memory"
	}
	return "cache"
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envStringAllowEmpty(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return strings.TrimSpace(v)
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
		log.Printf("Invalid %s=%q; expected number", key, v)
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		log.Printf("Invalid %s=%q; expected integer", key, v)
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		log.Printf("Invalid %s=%q; expected Go duration", key, v)
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
		log.Printf("Invalid %s=%q; expected true or false", key, v)
	}
	return fallback
}

func readConfigFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}
