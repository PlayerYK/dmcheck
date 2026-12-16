# dmcheck

Languages: English | [简体中文](README.zh-CN.md)

**[dmcheck.app](https://dmcheck.app)** offers free domain availability checks across multiple suffixes and compares registrar prices for available names.

## Features

- **Search and preview** — Enter a keyword or a name with a suffix, such as `my site.com`. The preview shows how the words join and which suffix you entered. You can edit and reorder the 15 default suffixes. Changes are saved in the browser.
- **Streaming results** — Press Enter or click Check to see the candidates immediately. Statuses fill in as they arrive. A domain entered with a suffix is pinned and scheduled first. Submit a new search to replace an active one, or retry incomplete lookups after a disconnect. Once the search finishes, available names lead the remaining results. The list distinguishes registered, registry-reserved, and unknown names and shows registration dates when available.
- **Details on demand** — Open a result to see its registrar, registration date, nameservers, status codes, and raw WHOIS where available. The list can show a confirmed status without waiting for a registrar referral. The drawer shows the current result while it loads a fresh lookup. Site screenshots and favicons load on demand.
- **Registrar comparison** — The live site shows the lowest listed first-year price for available domains with quotes. Open the comparison drawer to see USD registration and renewal prices where listed, along with price sources and registration links.
- **Shareable results** — Preview a compact PNG of the results, then copy, download, or share it where supported.
- **Interface** — Graphite and Carbon themes, a separate FAQ, and five languages (English, 中文, 日本語, 한국어, Español).

The Go service uses registry WHOIS and IANA-bootstrapped RDAP, with 83 suffixes mapped to WHOIS servers. It streams results over SSE, rate-limits requests by IP, and can cache results in Redis. The frontend and default configuration ship in a single binary.

## Quick Start

### Prerequisites

- Go 1.25.6+
- (Optional) Node.js 18+ for refreshing registrar price references
- (Optional) Redis for caching

### Run locally

```bash
go run .
```

The server starts on `http://localhost:3300` by default.

### Build

```bash
go build -o dmcheck .
./dmcheck
```

### Test search locally

```bash
go test -race ./...
node --test scripts/*.test.cjs
go test -run '^$' -bench '^BenchmarkSearch$' -benchtime=1x .
```

The benchmark compares full lookups, summaries, and summaries that prioritize `.net` on the current build. It uses the default suffix list, real scheduling, and simulated WHOIS and RDAP responses. It reports milliseconds to the first confirmed status, the `.net` result, and batch completion, plus the number of upstream calls. HTTP, Redis, and browser rendering are excluded.

The web client sends `mode=summary` to `/api/search`. An optional `priority=net` moves a suffix already in the batch to the front of the queue. JSON keeps the requested order. SSE sends each result once and ends with a `done` event. Omit `mode` for the full lookup path.

## Configuration

### Config files


| File                        | Description                     |
| --------------------------- | ------------------------------- |
| `config/whois-servers.json` | TLD → WHOIS server mapping      |
| `config/default-tlds.json`  | Default TLD list shown to users |
| `config/registrar-prices.json` | Optional registrar link templates and configured TLD price references; used only when `REGISTRAR_PRICES_ENABLED=true` |


### Registrar links and price comparison

Self-hosted installations start in availability-only mode. Set `REGISTRAR_PRICES_ENABLED=true` to include `registration_options` for available names. The comparison uses reference prices by suffix, sorted by first-year registration price. For suffixes without quotes, dmcheck shows registrar links. Confirm the final price and registration terms with the registrar.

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

All runtime environment variables are read in `config.go` and stored in the global `AppConfig`. Other packages should read configuration from `AppConfig` instead of calling `os.Getenv` directly.

For systemd deployments, keep overrides in one server-side file: `/opt/dmcheck/dmcheck.env`. The provided `deploy/dmcheck.service` loads it through `EnvironmentFile`. This file is not committed or deployed by GitHub Actions, so create it once on the server or copy a local private copy securely.

| Variable     | Default          | Description                                                  |
| ------------ | ---------------- | ------------------------------------------------------------ |
| `PORT`       | `3300`           | HTTP server port                                             |
| `REDIS_ADDR` | `localhost:6379` | Redis address (set empty to disable)                         |
| `RATE_LIMIT` | `2`              | Requests per second per IP                                   |
| `RATE_BURST` | `5`              | Rate limiter burst size                                      |
| `AVAILABLE_CACHE_TTL` | `0`              | Cache TTL for available domains; `0` disables available-result caching |
| `REGISTERED_CACHE_TTL` | `2160h`          | Max cache TTL for registered/reserved domains; registered domains are refreshed before expiry |
| `CACHE_TTL`  | (empty)          | Legacy alias for `AVAILABLE_CACHE_TTL`                       |
| `REGISTRAR_PRICES_ENABLED` | `false`          | Enables registrar links and price comparison from `config/registrar-prices.json` |
| `GA_ID`      | (empty)          | Google Analytics Measurement ID (omit to disable)            |
| `SITE_URL`   | `https://dmcheck.app` | Canonical site URL used in rendered SEO metadata             |
| `APP_VERSION` | build metadata  | Optional fixed version string shown in the UI; leave empty to use build/git metadata |


## Project Structure

```
├── main.go              # Entry point, routing, middleware
├── lookup.go            # Scheduling, shared lookups, and cancellation
├── whois.go             # WHOIS queries and parsing
├── rdap.go              # RDAP bootstrap and queries
├── handlers.go          # HTTP handlers (search, whois API)
├── ratelimit.go         # IP-based rate limiter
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

### 1. VPS prerequisites

- Ubuntu 20.04+ with Nginx installed
- Domain DNS A record pointing to VPS IP
- (Optional) Redis for caching

### 2. First-time server setup

```bash
# Create application directory and server-side env file
sudo mkdir -p /opt/dmcheck
sudo chown deployer:deployer /opt/dmcheck
sudo install -m 0644 deploy/dmcheck.env.example /opt/dmcheck/dmcheck.env
sudo chown deployer:deployer /opt/dmcheck/dmcheck.env

# Build locally and upload (or let GitHub Actions do it)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dmcheck .
scp dmcheck your-user@your-vps:/opt/dmcheck/

# Install systemd service
sudo cp deploy/dmcheck.service /etc/systemd/system/dmcheck.service
sudo systemctl daemon-reload
sudo systemctl enable dmcheck
sudo systemctl start dmcheck
```

### 3. Nginx + HTTPS

```bash
# Copy HTTP-only config and enable
sudo cp deploy/dmcheck.nginx /etc/nginx/sites-available/dmcheck
sudo ln -s /etc/nginx/sites-available/dmcheck /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx

# Issue certificate — certbot auto-adds SSL config to Nginx
sudo apt install certbot python3-certbot-nginx
sudo certbot --nginx -d dmcheck.app
```

Certbot will modify the Nginx config to add SSL listeners, redirect HTTP→HTTPS, and set up auto-renewal.

### 4. GitHub Actions auto-deploy

`main` is the default branch. The workflow in `.github/workflows/deploy.yml` builds and deploys on every push to `publish`. The site footer and `app-version` metadata show the running build.

Add these secrets in your GitHub repo (Settings → Secrets → Actions):


| Secret        | Value                      |
| ------------- | -------------------------- |
| `VPS_HOST`    | Your VPS IP or hostname    |
| `VPS_PORT`    | SSH port (if not 22)       |
| `VPS_USER`    | `deployer`                 |
| `VPS_SSH_KEY` | Private key for SSH access |


Flow: `git push origin publish` → GitHub Actions builds `linux/amd64` binary → `scp` to VPS → `systemctl restart dmcheck`. The workflow deploys the binary only; it does not upload or overwrite `/opt/dmcheck/dmcheck.env`.

### 5. Environment variables on VPS

Edit the environment file loaded by systemd. This is a persistent server-side file, not a committed repo file:

```bash
sudo nano /opt/dmcheck/dmcheck.env
```

```env
RATE_LIMIT=5
RATE_BURST=10
REGISTERED_CACHE_TTL=2160h
REGISTRAR_PRICES_ENABLED=true
GA_ID=G-XXXXXXXXXX
SITE_URL=https://dmcheck.app
# Leave empty to use the build/git-derived version.
APP_VERSION=
```

Then run:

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
