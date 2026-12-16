# Contributing to dmcheck

See the [English README](README.md) or [中文说明](README.zh-CN.md) for configuration and deployment. The operator guide covers token issuance, revocation and an offline verification request in [English](docs/api.md) and [简体中文](docs/api.zh-CN.md).

## Run locally

Use Go 1.25.6 or later and Node.js 18 or later for the JavaScript tests. From the repository root, run `go run .` and open [localhost:3300](http://localhost:3300/). Redis is optional. Set `REDIS_ADDR=` to skip the cache connection.

Go embeds `static/`, `adminui/` and the default files in `config/`. Rerun `go run .` or rebuild the binary after editing embedded files. Submitted searches can contact real registries. Use the automated tests or the [local playground](http://localhost:3300/api.html) for simulated results.

## Change the API or token manager

- **Developer API** — Keep `POST /api/v1/check` in sync with the [OpenAPI contract](static/openapi.json), `static/api.html`, `static/api.js` and `scripts/api.test.cjs`. The playground runs offline and never accepts tokens. Website search, details and preview have separate access rules and budgets.
- **Operator access** — Keep the UI for `/admin/tokens` in `adminui/`. The handlers in `admin_routes.go` and `token_admin.go` keep management separate from the public file server. With the API disabled, both management and batch queries return 404.
- **Test data** — Use disposable credentials, simulated lookups and `t.TempDir()` for SQLite tests. Keep databases outside all embedded directories. Exclude private environment files, databases, cookies and secrets from commits, logs and screenshots.

For a focused regression check, run the following tests. They exercise issuance, revocation, persistence, independent token limits, website priority and the offline examples without requiring Redis, registry access or a configured admin key.

```bash
go test -race -run '^Test(Token|DeveloperAPI|APIContact|OptionalRoutes|InstantAndAPIAccess)' .
node --test scripts/api.test.cjs
```

For UI changes, verify that closing the issuance dialog clears the full token and that refreshing the list shows only its last six characters. Check both desktop and mobile layouts.

## Add a translation

1. Copy `static/lang/en.json` to `static/lang/<code>.json`. Preserve all keys and interpolation placeholders.
2. Register the code in `SUPPORTED_LANGS` in `static/app.js`, `supportedLangs` in `main.go`, and `allLangs`, `htmlLangMap` and the FAQ language labels in `i18n.go`.
3. Add the language option and alternate link in `static/index.html`. Include both the home and FAQ URLs in `static/sitemap.xml` and update the locale cases in `faq_test.go`.

## Add a WHOIS server or default extension

- Map the final registry label to its WHOIS server in `config/whois-servers.json`. Include a representative, sanitized response in the lookup tests when parsing changes.
- Keep the order in `config/default-tlds.json` and `DEFAULT_TLDS` in `static/app.js` identical. Preview and developer API allowlists are configured separately.

## Before a pull request

Keep the change focused and describe how you verified it. For code changes, run the full checks from the repository root.

```bash
go test -race ./...
go vet ./...
node --test scripts/*.test.cjs
go build .
```
