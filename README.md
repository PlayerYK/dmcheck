# dmcheck

English · [简体中文](README.zh-CN.md) · [Release notes](CHANGELOG.md) · [Upgrade from V1.0](#upgrade-v1-0)

**[dmcheck](https://dmcheck.app)** is an open-source domain availability checker. Search many suffixes with one keyword or host a batch API on your own server.

Self-hosted sites can enable instant checks, registrar price comparisons and the developer API independently. **All three are off by default.** The hosted API on dmcheck.app remains in private beta.

[Quick start](#quick-start) · [API example](#self-hosted-batch-api) · [Operator guide](docs/api.md) · [Environment variables](#environment-variables) · [Deployment](#deployment)

## Features

- **Search and preview** — Enter a keyword or a name with a suffix, such as `my site.com`. The preview shows how the words join and which suffix you entered. You can edit and reorder the 15 default suffixes. Changes are saved in the browser.
- **Optional instant checks** — On configured sites, visitors can opt in to see results as they pause typing. Press Enter to fill in the same table, even if a preview found nothing.
- **Streaming results** — Press Enter or click Check to see the candidates immediately. Statuses fill in as they arrive. A domain entered with a suffix is pinned and scheduled first. Submit a new search to replace an active one, or retry incomplete lookups after a disconnect. Once the search finishes, available names lead the remaining results. The list distinguishes registered, registry-reserved, and unknown names and shows registration dates when available.
- **Details on demand** — Open a result to see its registrar, registration date, nameservers, status codes, and raw WHOIS where available. The list can show a confirmed status without waiting for a registrar referral. The drawer shows the current result while it loads a fresh lookup. Site screenshots and favicons load on demand.
- **Registrar comparison** — Operators can enable comparisons from a manually updated [price snapshot](#registrar-links-and-price-comparison). Coverage varies by suffix. Open the comparison drawer to see USD registration and renewal prices where listed, along with price sources and registration links.
- **Shareable results** — Preview a compact PNG of the results, then copy, download, or share it where supported.
- **Developer API** — Off by default. Operators issue and revoke tokens in a web console. Per-token limits apply by default. Callers need no account.
- **Interface** — Web search includes Graphite and Carbon themes, a separate FAQ, and five languages (English, 中文, 日本語, 한국어, Español).

The Go service uses registry WHOIS and IANA-bootstrapped RDAP, with 83 suffixes mapped to WHOIS servers. Web search streams results over SSE, applies per-IP limits and supports Redis caching. The frontend, default configuration and SQLite driver ship in one binary. Only instances that enable the developer API need a persistent token database.

## Quick Start

### Prerequisites

- Go 1.25.6+
- (Optional) Node.js 18+ for frontend tests or refreshing registrar price references
- (Optional) Redis for caching

### Run locally

```bash
go run .
```

Open [web search](http://localhost:3300/) or the [API playground](http://localhost:3300/api.html) on the default port `3300`. The app reads the process environment. Running `go run .` does not load `.env` automatically.

### Build

```bash
go build -o dmcheck .
./dmcheck
```

If you build from the v1.1.0 source archive without Git metadata, run `APP_VERSION=v1.1.0 ./dmcheck` or set `APP_VERSION=v1.1.0` in the service environment to pin the home page’s `app-version` metadata.

### Local tests

```bash
go test -race ./...
node --test scripts/*.test.cjs
go test -run '^$' -bench '^BenchmarkSearch$' -benchtime=1x .
```

The benchmark compares full lookups, summaries, and summaries that prioritize `.net` on the current build. It uses the default suffix list, real scheduling, and simulated WHOIS and RDAP responses. It reports milliseconds to the first confirmed status, the `.net` result, and batch completion, plus the number of upstream calls. HTTP, Redis, and browser rendering are excluded.

The web client sends `mode=summary` to `/api/search`. An optional `priority=net` moves a suffix already in the batch to the front of the queue. JSON keeps the requested order. SSE sends each result once and ends with a `done` event. Omit `mode` for a full lookup. Even when Redis has a registration summary, a full lookup fetches details such as the registrar and nameservers from the source.

### Web lookup limits

- Each search accepts up to 100 distinct extensions, including an explicitly entered suffix, and runs up to 16 lookups at once. Search and detail requests each have a 60-second lookup deadline. An interrupted stream keeps completed rows so the visitor can retry missing results.
- Each process handles up to 4 searches, 8 detail requests and 8 instant previews at once, with separate capacity for each. Full capacity returns 503 and per-IP throttling returns 429. Both include `Retry-After`. Empty or unavailable previews leave manual search available without showing a warning.
- Each process tracks up to 4,096 individual IPs. Additional visitors share a budget until space opens up. Configure the reverse proxy to overwrite client-supplied `X-Real-IP` and `X-Forwarded-For` headers and restrict direct access to the app port. WHOIS and RDAP replies larger than 1 MiB are discarded to avoid interpreting truncated records.

## Configuration

### Optional instant checks

Leave `INSTANT_TLDS` empty to hide the switch and disable the preview endpoint. Otherwise, set exact suffixes such as `com,co.uk` after checking each source’s terms. Visitors opt in for the current mode. Changing the mode requires a new opt-in.

- **Page only** · Set `REDIS_ADDR=` and leave `INSTANT_LIVE=false`. No names leave the browser while typing. It can reuse recent results on this page.
- **Cache only** · With Redis and `INSTANT_LIVE=false`, the browser can send a JSON POST to `/api/preview`. The server reads the cache shared by web searches and the batch API. A miss waits for submission.
- **Live** · Set `INSTANT_LIVE=true` only when the upstream allows previews. The page must also request live mode. Each batch may check one uncached domain, without referrals or retries. Server cache reads still work during upstream cooldown. If a configured Redis server is unreachable, even at startup, the server pauses previews. A later successful cache read restores them automatically. Set `REDIS_ADDR=` when running without Redis.

After 350 ms and at least three valid characters, the preview considers enabled suffixes in the first three selections or the one exact suffix typed. Press Enter to expand the same table. Only registered or reserved results checked in the last ten seconds can skip the normal search. A possible registration always goes through the submitted search path. A custom availability TTL can still apply there. The server never writes unfinished input to the shared cache. Avoid logging requests and bodies that contain names or credentials.

Previews have a 2.5 s deadline. Each IP has one request/second (burst 2) and 18 external lookups/minute (burst 6). Only one live preview runs at a time per process, with one lookup/second (burst 6). The server pauses external previews for 5 seconds after an inconclusive response or 30 seconds on an upstream restriction. Manual checks take priority.

### Self-hosted batch API

**Disabled by default.** Web search, domain details and instant checks work without developer tokens. Every instance serves `/api.html` and the [OpenAPI description](static/openapi.json). The playground uses simulated data in the browser. It never sends domain names or accepts credentials.

**Operators** — Set `API_ENABLED=true`, an admin key digest in `API_ADMIN_KEY_SHA256` and allowed suffixes in `API_TLDS`. Restart, then issue and revoke tokens at `/admin/tokens`. Set `API_CONTACT` to display a contact link in the playground. When disabled, the console and `POST /api/v1/check` return 404. The [operator guide](docs/api.md) covers setup, key generation, storage and upgrades.

**Callers** — Contact the operator privately for a token, base URL and allowed suffixes. Store your token on your backend. This Bash example assumes a local instance with the API enabled for `com,net`. First run `IFS= read -rs DMCHECK_API_KEY` on its own, paste the token and press Enter. For remote calls, use the issuing site's HTTPS URL.

```bash
DMCHECK_BASE_URL=http://localhost:3300
printf 'Authorization: Bearer %s\n' "$DMCHECK_API_KEY" | \
  curl -i "$DMCHECK_BASE_URL/api/v1/check" -H @- \
    -H 'Content-Type: application/json' \
    --data-raw '{"domains":["example.com","example.net"]}'
unset DMCHECK_API_KEY
```

- Send up to `API_MAX_BATCH` full names (default 20, counted before deduplication) and 8 KiB of JSON. Each result preserves its zero-based input `index`. The API omits prices and raw records.
- The API and web searches share in-flight summary lookups and, when enabled, a Redis cache. Confirmed results include `checked_at`. Cache hits keep the original check time and consume no domain quota.
- Each batch has 8 seconds for up to 16 concurrent checks across different targets. Queries to the same WHOIS host run one at a time. An empty WHOIS reply triggers one retry. If WHOIS cannot confirm a status, the server tries RDAP.
- Inspect each result on HTTP 200. A WHOIS or RDAP host that signals throttling enters a 30-second cooldown. Other hosts remain available. Retry only affected names marked `upstream_limited` after the cooldown. Even with `API_TLDS=*`, coverage varies. Never treat `unknown` as available.
- By default, each token refills at 30 requests and 60 domains per minute, with bursts of 3 requests and one batch of domains. Up to 3 requests can run concurrently per token. `API_BATCH_ONLY=true` removes these per-token limits for all callers on this instance. Batch size, authentication, timeouts and overload protection still apply.
- Missing, invalid or revoked tokens return 401. A token hitting its limits returns 429. The API returns 503 when capacity is full or the token store is unavailable. For 429 and 503, wait the number of seconds in `Retry-After`.

**Upgrading** — V1.0 had no developer API or tokens to migrate. The server ignores `API_ANONYMOUS` and `API_TOKEN_SHA256`. If you used either setting in an interim build, follow the [migration guide](docs/api.md#5-persistence-and-upgrades) to issue new tokens.

### Config files

| File                        | Description                     |
| --------------------------- | ------------------------------- |
| `config/whois-servers.json` | TLD → WHOIS server mapping      |
| `config/default-tlds.json`  | Default TLD list shown to users |
| `config/registrar-prices.json` | Optional registrar link templates and configured TLD price references; used only when `REGISTRAR_PRICES_ENABLED=true` |

### Registrar links and price comparison

Set `REGISTRAR_PRICES_ENABLED=true` to include `registration_options` for available names. Prices come from a manually updated snapshot, sorted by first-year registration price. They are estimates only. For suffixes without quotes, dmcheck shows registrar links. Confirm availability, final prices and terms with the registrar.

The 2026-11-06 snapshot in `config/registrar-prices.json` has 6 registrar channels. Four provide prices across 1,183 suffixes, including 497 multi-label suffixes.

| Registrar | Priced suffixes | Channel |
| --------- | --------------: | ------- |
| Cloudflare Registrar | 418 | Price comparison and registration dashboard |
| Porkbun | 638 | Price comparison and registration search |
| Dynadot | 816 | Price comparison and registration search |
| OVHcloud | 900 | Price comparison and registration search using the Worldwide USD price list |
| Namecheap | 0 | Registration search link |
| Spaceship | 0 | Registration search link |

### Updating registrar price references

Refresh the price table manually as needed. From the repo root, check the price sources with a dry run.

```bash
node scripts/update-registrar-prices.mjs --dry-run
```

- Run the command again without `--dry-run` to write `config/registrar-prices.json`. Use `--date=YYYY-MM-DD` to set the snapshot date explicitly.
- The script fetches official USD price pages from Cloudflare, Porkbun, Dynadot, and OVHcloud. Cloudflare and OVHcloud price rows are rebuilt from quotes that include both registration and renewal.
- The price table is written only when all sources pass their minimum row counts (Cloudflare 300, Porkbun 100, Dynadot 300, and OVHcloud 600). Review the printed coverage before committing the generated file.

### Environment variables

See the [example configuration](deploy/dmcheck.env.example). `RATE_LIMIT` and `RATE_BURST` apply to web search and details. Instant checks and the developer API have independent limits.

For systemd deployments, keep overrides in `/opt/dmcheck/dmcheck.env`. The provided `deploy/dmcheck.service` loads it through `EnvironmentFile`. Create the file once on the server and keep it out of Git. GitHub Actions leaves it untouched.

Redis lifetimes apply to new writes. Shortening a TTL leaves the original expiration time on existing entries with a valid `checked_at`. The service ignores V1.0 entries that lack this timestamp.

| Variable     | Default          | Description                                                  |
| ------------ | ---------------- | ------------------------------------------------------------ |
| `PORT`       | `3300`           | HTTP server port                                             |
| `REDIS_ADDR` | `localhost:6379` | Redis address (set empty to disable)                         |
| `RATE_LIMIT` | `2`              | Per-IP request refill per second for web search and details |
| `RATE_BURST` | `5`              | Per-IP request burst for web search and details |
| `INSTANT_TLDS` | (empty) | Exact suffixes enabled for opt-in previews, separated by commas |
| `INSTANT_LIVE` | `false` | Permit one external lookup on an opt-in preview miss |
| `API_ENABLED` | `false` | Enable the operator console and token-authenticated API |
| `API_PRIVATE_BETA` | `false` | Show private beta messaging in the playground and FAQ and hide the contact link. Authentication stays the same |
| `API_ADMIN_KEY_SHA256` | (empty) | Admin key SHA-256 digest, 64 hexadecimal characters |
| `API_TLDS` | (empty) | Empty disables the API. Use comma-separated exact suffixes or `*` alone for all syntactically valid suffixes, including multi-label ones |
| `API_CONTACT` | (empty) | Public contact link on the enabled site, `mailto:` or `https://` |
| `API_DB_PATH` | `data/dmcheck-tokens.sqlite` | Private SQLite file, relative to the working directory or absolute |
| `API_BATCH_ONLY` | `false` | Disable per-token request rate, domain quota and concurrency limits for all API callers |
| `API_MAX_BATCH` | `20` | Raw input count limit, 1–20. Also sets the domain burst when per-token limits are active |
| `API_DOMAINS_PER_MINUTE` | `60` | Per-token domain refill rate, 1–60. Applies when `API_BATCH_ONLY=false` |
| `AVAILABLE_CACHE_TTL` | `0` | Cache lifetime for available domains. `0` disables caching for these results |
| `REGISTERED_CACHE_TTL` | `2160h` | Maximum lifetime for registered and reserved results (90 days by default). Even limits under an hour apply. `0` disables caching for both |
| `CACHE_TTL` | (empty) | Legacy fallback for `AVAILABLE_CACHE_TTL` only |
| `REGISTRAR_PRICES_ENABLED` | `false`          | Enables registrar links and price comparison from `config/registrar-prices.json` |
| `GA_ID`      | (empty)          | Google Analytics Measurement ID (omit to disable)            |
| `SITE_URL` | `https://dmcheck.app` | Public site origin for canonical links (including `/privacy.html` and `/tos.html`), `/robots.txt` and `/sitemap.xml` |
| `APP_VERSION` | build metadata  | Optional fixed version string in the `app-version` meta tag. Defaults to build/git metadata |

## Project Structure

```
├── main.go              # Entry point, routing, middleware
├── seo.go               # Site URL, robots.txt, sitemap and legal pages
├── lookup.go            # Scheduling, shared lookups, and cancellation
├── whois.go             # WHOIS queries and parsing
├── rdap.go              # RDAP bootstrap and queries
├── handlers.go          # Web search and domain details
├── preview.go           # Instant checks and upstream cooldown
├── ratelimit.go         # Web IP limits and concurrency protection
├── developer_api.go     # Batch domain API
├── developer_limits.go  # Per-token limits and overload protection
├── admin_routes.go      # Console routes and operator contact link
├── token_admin.go       # Operator sessions, token issuance and revocation
├── token_store.go       # SQLite persistence
├── adminui/             # Token management console
├── CHANGELOG.md         # Release notes in English and Chinese
├── docs/                # Operator guides in English and Chinese
├── config.go            # Configuration and environment loading
├── config/
│   ├── whois-servers.json
│   ├── default-tlds.json
│   └── registrar-prices.json
├── scripts/
│   └── update-registrar-prices.mjs
├── static/
│   ├── index.html       # Main page
│   ├── app.js           # Frontend logic + i18n
│   ├── api.html         # Offline API playground
│   ├── openapi.json     # Developer API contract
│   ├── faq.html         # FAQ
│   ├── style.css
│   ├── lang/            # Translation files
│   │   ├── en.json
│   │   ├── zh.json
│   │   ├── ja.json
│   │   ├── ko.json
│   │   └── es.json
│   ├── tos.html
│   ├── privacy.html
│   └── legal.css
└── deploy/              # systemd, env-file & nginx configs
```

## Deployment

<a id="upgrade-v1-0"></a>

### Upgrade from V1.0 to v1.1.0

**The V1.0 systemd unit does not read `/opt/dmcheck/dmcheck.env`.** GitHub Actions only replaces the binary and restarts the service. Update the unit on the server even if you use automatic deployment.

1. Back up the current binary and configuration. Keep `data/` and any custom files in `config/`. Run `sudo systemctl cat dmcheck` to review the unit and any drop-ins created with `systemctl edit`.
2. Keep the existing `/opt/dmcheck/dmcheck.env`. If missing, create it from the [example](deploy/dmcheck.env.example) with mode `0600`. Merge custom `Environment=` entries as plain `KEY=value` lines, including port, Redis and rate limits. Set `SITE_URL` to your public origin, for example `https://example.org`.
3. Review Redis settings. V1.0 used one `CACHE_TTL` (default `5m`). It now covers only available names. An explicit `AVAILABLE_CACHE_TTL` takes precedence, and the template sets it to `0` (off). Registered and reserved names use `REGISTERED_CACHE_TTL` (default maximum `2160h`, or 90 days). To keep a previous `10m` limit for both groups, set both new variables to `10m`.
4. Update the [systemd unit](deploy/dmcheck.service) by adding `EnvironmentFile=-/opt/dmcheck/dmcheck.env` under `[Service]` in the installed unit or a drop-in. Remove duplicate `Environment=` entries after moving them. Preserve other service settings.

For a manual upgrade, build the v1.1.0 binary for your server and upload it as `/opt/dmcheck/dmcheck.new` with execute permission. Run the following on the VPS. If GitHub Actions already deployed the binary, skip the first command.

```bash
sudo mv /opt/dmcheck/dmcheck.new /opt/dmcheck/dmcheck
sudo systemctl daemon-reload
sudo systemctl restart dmcheck
sudo systemctl is-active dmcheck
```

Check the home page and confirm that `/robots.txt` points to your own sitemap.

### 1. VPS prerequisites

- Ubuntu 20.04+ with Nginx installed
- Domain DNS A record pointing to VPS IP
- (Optional) Redis for caching

### 2. First-time server setup

The examples assume a `deployer` service user. Install the environment template only once. On upgrades, keep the existing environment file and `data/` directory to preserve the operator's settings and token records.

```bash
# Run on the VPS from a directory containing the deploy/ templates
sudo mkdir -p /opt/dmcheck
sudo chown deployer:deployer /opt/dmcheck
if ! sudo test -e /opt/dmcheck/dmcheck.env; then
  sudo install -o deployer -g deployer -m 0600 deploy/dmcheck.env.example /opt/dmcheck/dmcheck.env
fi
```

On your development machine, build and upload the Linux amd64 binary from the source directory. Skip this step if GitHub Actions deploys it.

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dmcheck .
scp dmcheck deployer@your-vps:/opt/dmcheck/
```

Back on the VPS, install and start the systemd service.

```bash
sudo cp deploy/dmcheck.service /etc/systemd/system/dmcheck.service
sudo systemctl daemon-reload
sudo systemctl enable dmcheck
sudo systemctl start dmcheck
```

### 3. Nginx + HTTPS

Replace `dmcheck.app` in the [Nginx template](deploy/dmcheck.nginx) and commands with your own domain. Set `SITE_URL` accordingly. The template redirects `www`, so point both hostnames to the server and include both in the certificate. For remote admin access, use HTTPS with a same-host loopback proxy as described in the [operator guide](docs/api.md).

```bash
# Copy HTTP-only config and enable
sudo cp deploy/dmcheck.nginx /etc/nginx/sites-available/dmcheck
sudo ln -s /etc/nginx/sites-available/dmcheck /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx

# Issue certificate — certbot auto-adds SSL config to Nginx
sudo apt install certbot python3-certbot-nginx
sudo certbot --nginx -d dmcheck.app -d www.dmcheck.app
```

Check HTTPS for both hostnames and the `www` redirect. Verify that the proxy forwards the original host, scheme and client address before enabling the console.

### 4. GitHub Actions auto-deploy

`main` is the default branch. The workflow in `.github/workflows/deploy.yml` builds and deploys on every push to `publish`. The `app-version` meta tag on the home page identifies the running build.

Configure the deployment secrets under Settings → Secrets → Actions in your GitHub repository.

| Secret        | Value                      |
| ------------- | -------------------------- |
| `VPS_HOST`    | Your VPS IP or hostname    |
| `VPS_PORT`    | SSH port (if not 22)       |
| `VPS_USER`    | `deployer`                 |
| `VPS_SSH_KEY` | Private key for SSH access |

The [deployment workflow](.github/workflows/deploy.yml) uploads only the `linux/amd64` binary and restarts the service. The operator manages the systemd unit, `/opt/dmcheck/dmcheck.env` and the default database `/opt/dmcheck/data/dmcheck-tokens.sqlite` on the server. After a restart, operators sign in again. Tokens and revocations persist in the database.

### 5. Environment variables on VPS

Replace the sample `SITE_URL` with your site's URL. This example enables price comparison and leaves the API off. To enable the API, follow the [operator guide](docs/api.md) and add the API settings to the same file.

```bash
sudo nano /opt/dmcheck/dmcheck.env
```

```env
RATE_LIMIT=5
RATE_BURST=10
REGISTERED_CACHE_TTL=2160h
REGISTRAR_PRICES_ENABLED=true
GA_ID=
SITE_URL=https://example.org
# Leave empty to use the build/git-derived version.
APP_VERSION=
```

Restart the service after saving the file.

```bash
sudo systemctl daemon-reload
sudo systemctl restart dmcheck
```

## Acknowledgments

- [IANA](https://data.iana.org/rdap/dns.json) — RDAP bootstrap data
- [rdap.org](https://rdap.org) — RDAP query fallback
- [screenshot.domains](https://screenshot.domains) — website screenshots
- [favicon.im](https://favicon.im) — website favicons
- Registration price references from [Cloudflare](https://pricing.registrar.cloudflare.com/), [Porkbun](https://porkbun.com/products/domains/), [Dynadot](https://www.dynadot.com/domain/prices), and [OVHcloud](https://www.ovhcloud.com/en/domains/tld/)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines on adding translations, WHOIS servers, and submitting pull requests.

## License

[AGPL-3.0](LICENSE)
