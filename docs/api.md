# Operator guide for the self-hosted API

[README](../README.md) · [简体中文](api.zh-CN.md) · [Example configuration](../deploy/dmcheck.env.example) · [OpenAPI](../static/openapi.json)

To explore requests and responses, run dmcheck and open the [local playground](http://localhost:3300/api.html). It runs entirely in the browser with simulated data. No token or API configuration is required.

| Route | Disabled by default | Enabled |
| --- | --- | --- |
| `/api.html` | Offline simulation | Same simulation. A valid `API_CONTACT` appears only when private beta mode is off |
| `/admin/tokens` | 404 | The operator signs in with the admin key to issue, list and revoke tokens |
| `POST /api/v1/check` | 404 | Every call requires a bearer token from this instance |

Web search and instant checks keep their own settings. Enabling the batch API adds no user accounts, billing or self-service token issuance.

## 1. Enable the API

Confirm that your sources permit batch API access for the suffixes you enable. `API_TLDS` is independent of `INSTANT_TLDS`.

- Leave `API_TLDS` empty to keep the API and token console disabled.
- A comma-separated list such as `com,net` matches exact suffixes. Allowing `uk` does not include `co.uk`.
- Only `API_TLDS=*` allows all syntactically valid suffixes, including multi-label suffixes such as `co.uk`. Mixing `*` with a list does not enable all suffixes. WHOIS and RDAP coverage varies, so a permitted name can still return `unknown`.

Generate a separate admin key in a password manager and save it there. For example, use 64 random hexadecimal characters. Run the following command in an interactive terminal and paste the key at the hidden prompt. This step uses Python 3 to print just the digest setting.

```bash
python3 -c 'import getpass, hashlib
key = getpass.getpass("Admin key > ")
if key:
    print("API_ADMIN_KEY_SHA256=" + hashlib.sha256(key.encode()).hexdigest())'
```

**Local development** — Paste the printed `API_ADMIN_KEY_SHA256=…` assignment into the same shell and run it. From the repository root, start the app as follows. The app reads the process environment. Running `go run .` does not load `.env` automatically.

```bash
export API_ADMIN_KEY_SHA256
API_ENABLED=true API_TLDS=com,net go run .
```

**With systemd** — Put the same digest line and the settings below in `/opt/dmcheck/dmcheck.env`, then run `sudo systemctl restart dmcheck`. Replace the example email with your address or an HTTPS contact page. Leave `API_CONTACT` empty to hide the link. Keep secrets out of this public URL.

```env
API_ENABLED=true
API_TLDS=com,net
API_PRIVATE_BETA=false
API_CONTACT=mailto:owner@example.org
API_DB_PATH=data/dmcheck-tokens.sqlite
```

Set `API_PRIVATE_BETA=true` to announce a private beta in the playground and FAQ. The playground hides the contact link even when `API_CONTACT` is set. This only changes public messaging. The API still requires `API_ENABLED=true` and a valid token for each call.

Use HTTPS for remote access. Follow the [Nginx example](../deploy/dmcheck.nginx) to proxy over loopback on the same host and overwrite `Host`, `X-Forwarded-Proto`, `X-Real-IP` and `X-Forwarded-For`. Management requests only trust proxy headers from a loopback peer. On a nonstandard port, preserve the external port in `Host`. Restrict direct access to the application port. Keep authentication headers, cookies and request and response bodies out of proxy logs.

## 2. Issue a token

1. Applicants contact you privately without creating an account. Open the [local console](http://localhost:3300/admin/tokens?lang=en) or `/admin/tokens` on your own site. Sign in with the original admin key. The digest is for server configuration only.
2. Select **Create token** and enter a note of 1–80 characters, such as “Studio website”. Issue a separate token for each project so you can revoke access independently.
3. **The full token appears once.** Copy it and deliver it privately along with the site URL and allowed suffixes. If clipboard access is blocked, select and copy the text manually. Keep the admin key private.
4. Identify a token by its note and final six characters. If you lose the response, check the list first. Revoke a token you could not save and issue a replacement. Revocation permanently blocks new calls with that token.

Admin sessions last 30 minutes and end on sign-out or restart. To rotate the admin key, replace its digest and restart. Issued tokens in the same database remain valid until revoked.

## 3. Verify issuance and revocation

Use a dedicated test token to check the flow without contacting a registry. In Bash, run `IFS= read -rs DMCHECK_API_KEY` on its own, paste the test token and press Enter. Then run the following command. For remote testing, use the issuing site's HTTPS URL.

```bash
DMCHECK_BASE_URL=http://localhost:3300
printf 'Authorization: Bearer %s\n' "$DMCHECK_API_KEY" | \
  curl -i "$DMCHECK_BASE_URL/api/v1/check" -H @- \
    -H 'Content-Type: application/json' \
    --data-raw '{"domains":["bad"]}'
```

The name `bad` deliberately lacks a suffix. A valid token should yield HTTP 200 with the following response. Refresh the console to see **Last used**.

```json
{"results":[{"index":0,"domain":"bad","status":"unknown","error":"invalid_domain"}]}
```

Check the note and ending of the test token, revoke it and repeat the command. Expect HTTP 401. Run `unset DMCHECK_API_KEY` when done. The [README](../README.md#self-hosted-batch-api) shows a real lookup.

## 4. Limits and troubleshooting

Every call requires a valid token. The JSON body can contain up to `API_MAX_BATCH` names before deduplication (default 20, range 1–20) and must fit within 8 KiB.

- **Default (`API_BATCH_ONLY=false`)** — Each token refills at 30 requests and `API_DOMAINS_PER_MINUTE` domains per minute (default 60, range 1–60). Bursts allow 3 requests and one batch of domains. Each token can have up to 3 requests in flight. An authenticated request consumes request capacity before body validation. Each distinct, valid, allowed name counts once per batch when its lookup starts. Cache hits consume no domain quota.
- **`API_BATCH_ONLY=true`** — This instance limits callers only by batch size. It disables the per-token request rate, domain quota and 3-request concurrency limit. Authentication, body size and the protections below still apply.

**Cache and lookup order** — The API and web searches share in-flight summary lookups for the same domain. When Redis is enabled, both read and write the same summaries. A cache hit keeps the original `checked_at` time. Missing, invalid or future timestamps trigger a fresh lookup. Registered and reserved results use `REGISTERED_CACHE_TTL`. Available results are cached only when `AVAILABLE_CACHE_TTL` is positive. Unknown results are never cached. If Redis is unavailable, the API can still run live checks.

After a fresh check, the service uses a single-key Redis script to replace an invalid timestamped entry or remove it if availability caching is off. The original value must still match. If Redis denies `EVAL`, invalid entries are ignored until expiry.

For an uncached name, the server queries the configured WHOIS host. It retries an empty reply once after 500 ms. If WHOIS is unavailable or inconclusive, it tries RDAP. The summary lookup skips registrar referrals.

**Capacity and deadlines** — Each process accepts up to 32 API HTTP requests and up to 4 batches of live checks at once. While a manual web lookup is active, the process admits new batches only if fewer than 2 are running. Accepted batches continue. A batch can check up to 16 different targets concurrently. Queries to the same WHOIS host run one at a time, with manual web queries first. The entire batch of lookups shares an 8-second deadline. Completed results are preserved and unfinished names return `timeout`.

**Upstream throttling** — An explicit WHOIS busy or rate-limit message or an RDAP HTTP 429 starts a 30-second cooldown for that host and protocol in this process. Suffixes using the same host and protocol share the cooldown. Other services and cached results remain available. If throttling leaves a name unresolved, its row returns `unknown` with `upstream_limited` in an HTTP 200 response.

| Symptom | What to check |
| --- | --- |
| Both the console and the API return 404 | Check the startup logs, `API_ENABLED`, digest format, suffixes, limit ranges and database permissions. Invalid settings or a storage failure at startup leave web search available |
| Admin sign-in returns 403 or 429 | For 403, check HTTPS, browser origin, proxy host and port. Each IP can make 5 failed attempts before throttling. One attempt recovers per minute |
| Old entries are missing | Check the working directory and `API_DB_PATH`. A new path can create an empty database. Locate the original file before reissuing tokens |
| API returns 401 | Check the issuing site, bearer header and revocation status. Admin keys cannot authorize lookups |
| API returns 429 | With `API_BATCH_ONLY=false`, the token has exhausted its request, domain or concurrency allowance. Wait the number of seconds in `Retry-After` |
| API returns 503 | Capacity is full or the token store is unavailable. Honor `Retry-After` and check storage and server logs if failures persist |
| HTTP 200 contains `upstream_limited` | Wait 30 seconds, then retry only the affected names |
| HTTP 200 contains `unknown` | Inspect each item's `error`. Correct invalid names and unsupported suffixes first. An inconclusive result does not imply availability |

## 5. Persistence and upgrades

**Upgrading from V1.0?** That release had no developer API or tokens to migrate. Follow the [server upgrade steps](../README.md#upgrade-v1-0). The API stays off until you enable it. The legacy settings below apply only to installations that used an interim build with those settings.

- **Storage** — SQLite is embedded. Relative paths resolve from the working directory. With the [provided service](../deploy/dmcheck.service), the default is `/opt/dmcheck/data/dmcheck-tokens.sqlite`. Use a private, persistent directory writable by the service, outside `static/`, `adminui/` and `config/`. Use a regular file with mode `0600`. Symlinks and files with group or other permissions are rejected.
- **Backups** — Protect the database and its backups. It stores hashes of the token and issuance request ID, a record ID, note, token ending and timestamps. Restoring an older backup can reactivate tokens revoked since it was taken. Reconcile revocations before restoring access.
- **Pause access** — Set `API_ENABLED=false` and restart. Keep the database and use the same file when enabling access again.
- **Legacy configurations** — Remove `API_ANONYMOUS` and `API_TOKEN_SHA256`. The current version ignores both. Set a separate admin key and issue new tokens to previous callers. Before rolling back to a version that uses the legacy settings, clear `API_TLDS` and both legacy settings as well. Older versions may ignore `API_ENABLED`.
