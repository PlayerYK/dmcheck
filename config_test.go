package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func clearRuntimeEnv(t *testing.T) {
	t.Helper()
	keys := []string{
		"PORT",
		"REDIS_ADDR",
		"RATE_LIMIT",
		"RATE_BURST",
		"CACHE_TTL",
		"AVAILABLE_CACHE_TTL",
		"REGISTERED_CACHE_TTL",
		"REGISTRAR_PRICES_ENABLED",
		"INSTANT_TLDS",
		"INSTANT_LIVE",
		"API_TLDS",
		"API_ENABLED", "API_PRIVATE_BETA", "API_ADMIN_KEY_SHA256", "API_CONTACT", "API_DB_PATH",
		"API_TOKEN_SHA256",
		"API_ANONYMOUS",
		"API_BATCH_ONLY",
		"API_MAX_BATCH",
		"API_DOMAINS_PER_MINUTE",
		"GA_ID",
		"SITE_URL",
		"APP_VERSION",
	}
	for _, key := range keys {
		key := key
		value, ok := os.LookupEnv(key)
		os.Unsetenv(key)
		t.Cleanup(func() {
			if ok {
				os.Setenv(key, value)
			} else {
				os.Unsetenv(key)
			}
		})
	}
}

func TestLoadEnvConfigDefaults(t *testing.T) {
	clearRuntimeEnv(t)
	cfg := loadEnvConfig()

	if cfg.Port != "3300" {
		t.Fatalf("Port = %q, want 3300", cfg.Port)
	}
	if cfg.RedisAddr != "localhost:6379" {
		t.Fatalf("RedisAddr = %q, want localhost:6379", cfg.RedisAddr)
	}
	if cfg.RateLimit != rate.Limit(2) || cfg.RateBurst != 5 {
		t.Fatalf("rate config = %v/%d, want 2/5", cfg.RateLimit, cfg.RateBurst)
	}
	if cfg.AvailableCacheTTL != 0 {
		t.Fatalf("AvailableCacheTTL = %v, want 0", cfg.AvailableCacheTTL)
	}
	if cfg.RegisteredCacheTTL != 90*24*time.Hour {
		t.Fatalf("RegisteredCacheTTL = %v, want 2160h", cfg.RegisteredCacheTTL)
	}
	if cfg.RegistrarPricesEnabled {
		t.Fatalf("RegistrarPricesEnabled = true, want false")
	}
	if len(cfg.InstantTLDs) != 0 || cfg.instantMode() != "off" {
		t.Fatal("instant queries must be disabled by default")
	}
	if cfg.SiteURL != "https://dmcheck.app" {
		t.Fatalf("SiteURL = %q, want https://dmcheck.app", cfg.SiteURL)
	}
}

func TestLoadEnvConfigOverrides(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("PORT", "4400")
	t.Setenv("REDIS_ADDR", "")
	t.Setenv("RATE_LIMIT", "7.5")
	t.Setenv("RATE_BURST", "12")
	t.Setenv("CACHE_TTL", "3m")
	t.Setenv("AVAILABLE_CACHE_TTL", "9m")
	t.Setenv("REGISTERED_CACHE_TTL", "48h")
	t.Setenv("REGISTRAR_PRICES_ENABLED", "true")
	t.Setenv("INSTANT_TLDS", " .COM, co.uk ,com,*,.bad..tld,>")
	t.Setenv("INSTANT_LIVE", "true")
	t.Setenv("GA_ID", "G-TEST")
	t.Setenv("SITE_URL", "https://example.test/")
	t.Setenv("APP_VERSION", "v-test")

	cfg := loadEnvConfig()

	if cfg.Port != "4400" {
		t.Fatalf("Port = %q, want 4400", cfg.Port)
	}
	if cfg.RedisAddr != "" {
		t.Fatalf("RedisAddr = %q, want empty string", cfg.RedisAddr)
	}
	if cfg.RateLimit != rate.Limit(7.5) || cfg.RateBurst != 12 {
		t.Fatalf("rate config = %v/%d, want 7.5/12", cfg.RateLimit, cfg.RateBurst)
	}
	if cfg.AvailableCacheTTL != 9*time.Minute {
		t.Fatalf("AvailableCacheTTL = %v, want 9m", cfg.AvailableCacheTTL)
	}
	if cfg.RegisteredCacheTTL != 48*time.Hour {
		t.Fatalf("RegisteredCacheTTL = %v, want 48h", cfg.RegisteredCacheTTL)
	}
	if !cfg.RegistrarPricesEnabled {
		t.Fatalf("RegistrarPricesEnabled = false, want true")
	}
	if cfg.instantMode() != "live" || len(cfg.InstantTLDs) != 2 || cfg.InstantTLDs[0] != "com" || cfg.InstantTLDs[1] != "co.uk" {
		t.Fatalf("invalid instant suffix configuration: %v", cfg.InstantTLDs)
	}
	if cfg.GAID != "G-TEST" || cfg.SiteURL != "https://example.test" || cfg.AppVersion != "v-test" {
		t.Fatalf("site config = %+v", cfg)
	}
}

func TestPrivateBetaIsOnlyAnAnnouncement(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("API_TLDS", "com,net")
	t.Setenv("API_ADMIN_KEY_SHA256", strings.Repeat("a", 64))
	t.Setenv("API_PRIVATE_BETA", "true")
	if cfg := loadEnvConfig(); cfg.apiPrivateBeta() || cfg.DeveloperAPI.enabled() {
		t.Fatal("announcement must not enable the API")
	}
	t.Setenv("API_ENABLED", "true")
	if !loadEnvConfig().apiPrivateBeta() {
		t.Fatal("missing private beta notice")
	}
	t.Setenv("API_PRIVATE_BETA", "")
	if cfg := loadEnvConfig(); cfg.apiPrivateBeta() || !cfg.DeveloperAPI.enabled() {
		t.Fatal("self-hosted API should not default to beta")
	}
}

func TestInstantAndAPIAccess(t *testing.T) {
	clearRuntimeEnv(t)
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("developer API enabled by default")
	}
	t.Setenv("INSTANT_TLDS", "com")
	if loadEnvConfig().instantMode() != "cache" {
		t.Fatal("listing suffixes must not enable live checks")
	}
	t.Setenv("REDIS_ADDR", "")
	if loadEnvConfig().instantMode() != "memory" {
		t.Fatal("without Redis the default must stay in the browser")
	}
	t.Setenv("API_TLDS", " .COM, co.uk, com,*,")
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("a suffix list alone is insufficient")
	}
	t.Setenv("API_ANONYMOUS", "true")
	t.Setenv("API_TOKEN_SHA256", strings.Repeat("b", 64))
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("legacy settings must not enable API")
	}
	t.Setenv("API_ENABLED", "true")
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("missing admin key must disable API")
	}
	t.Setenv("API_ADMIN_KEY_SHA256", strings.Repeat("a", 64))
	t.Setenv("API_CONTACT", "mailto:owner@example.org")
	t.Setenv("API_DB_PATH", "/tmp/db.sqlite")
	t.Setenv("API_MAX_BATCH", "3")
	t.Setenv("API_DOMAINS_PER_MINUTE", "9")
	api := loadEnvConfig().DeveloperAPI
	if !api.enabled() || api.Contact != "mailto:owner@example.org" || api.DBPath != "/tmp/db.sqlite" || len(api.TLDs) != 2 || api.TLDs[1] != "co.uk" || api.MaxBatch != 3 || api.DomainsPerMinute != 9 {
		t.Fatal("custom API controls not applied")
	}
	for _, key := range []string{"API_MAX_BATCH", "API_DOMAINS_PER_MINUTE"} {
		for _, invalid := range []string{"-1", "0", "invalid", "61"} {
			t.Setenv(key, invalid)
			if loadEnvConfig().DeveloperAPI.enabled() {
				t.Errorf("invalid %s must disable the API", key)
			}
		}
		t.Setenv(key, "")
	}
}

func TestDeveloperAPISuffixAndQuotaSettings(t *testing.T) {
	clearRuntimeEnv(t)
	t.Setenv("API_ENABLED", "true")
	t.Setenv("API_ADMIN_KEY_SHA256", strings.Repeat("a", 64))
	t.Setenv("INSTANT_TLDS", "*")
	t.Setenv("INSTANT_LIVE", "true")
	t.Setenv("API_TLDS", " * ")
	cfg := loadEnvConfig()
	api := cfg.DeveloperAPI
	if !api.enabled() || !allDeveloperSuffixes(api.TLDs) || cfg.instantMode() != "off" {
		t.Fatal("a standalone wildcard must enable all suffixes only for the API")
	}
	if api.BatchOnly || api.MaxBatch != 20 || api.DomainsPerMinute != 60 {
		t.Fatal("the wildcard must preserve default Token quotas and batch size")
	}
	t.Setenv("API_BATCH_ONLY", "true")
	t.Setenv("API_DOMAINS_PER_MINUTE", "invalid")
	t.Setenv("API_MAX_BATCH", "7")
	t.Setenv("API_TLDS", "*,co.uk")
	api = loadEnvConfig().DeveloperAPI
	if !api.enabled() || !api.BatchOnly || api.MaxBatch != 7 || len(api.TLDs) != 1 || api.TLDs[0] != "co.uk" {
		t.Fatal("batch-only mode must retain a configured allowlist and batch size")
	}
	for _, raw := range []string{"", "*,", "*,*", "*.com", "*,bad..suffix"} {
		t.Setenv("API_TLDS", raw)
		if loadEnvConfig().DeveloperAPI.enabled() {
			t.Errorf("API_TLDS=%q must not enable the API", raw)
		}
	}
	t.Setenv("API_TLDS", "*")
	t.Setenv("API_MAX_BATCH", "21")
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("batch-only mode must reject an invalid batch size")
	}
	t.Setenv("API_MAX_BATCH", "")
	t.Setenv("API_BATCH_ONLY", "invalid")
	if loadEnvConfig().DeveloperAPI.enabled() {
		t.Fatal("a typo must not silently bypass Token quotas")
	}
}
