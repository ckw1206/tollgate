# Operations

## Backups

Back up **Postgres and `ENCRYPTION_KEY` together**. Provider credentials are stored encrypted with AES-256-GCM under that key. Everything else in the database is plaintext or hashed and doesn't depend on it.

| Lost | Impact |
|---|---|
| `ENCRYPTION_KEY` | Every provider credential is unreadable. Re-enter them as in the rotation steps below. Users, keys, budgets, and spend are unaffected. |
| Postgres | Everything. Restore from backup. |
| Redis | Active sessions (everyone signs in again), current rate-limit windows, and login throttles. Safe to lose. |

## Changing `ENCRYPTION_KEY`

There is no rotation tool. When the server starts with a different key:
- each credential that fails to decrypt logs `credential failed to decrypt (wrong ENCRYPTION_KEY?)`;
- each model using it logs `skipping model: credential unavailable` and is not served;
- the server still starts.

To rotate, start with the new key, then edit each credential, choose **Replace** and paste its secret again. Models keep using the same credential. Until then, a credential whose secret no longer decrypts can't be renamed or tested with its saved secret.

The same Edit → Replace rotates a provider's API key. Creating, editing or deleting a credential and editing a model all reload the model registry, so no restart is needed.

## API key rotation

Owners (and admins, for any key) rotate a key from the console: **API keys → Rotate**, or `POST /console/api/v1/keys/{id}/rotate` with `{"grace_seconds": N}`.

- A new key is issued with the same owner, group, models, limits, spend counter and expiry. The old key is renamed `… (rotated)` and keeps working for the chosen grace window (0 = revoke now, up to 7 days), or until its own expiry if that is sooner.
- A rotated key can't be rotated again or edited (both return 400); revoke it early if every client has switched. Watch its **Last used** column to see when they have.
- During the grace window the old and new keys have separate key-level spend counters and RPM/TPM buckets. Each rotation can therefore add one more key's worth of key-level allowance for up to 7 days (chained rotations add more). The **group** budget and limits cover all of a group's keys together and remain the hard ceiling.
- When an admin rotates someone else's key, the admin receives the new secret; usage still bills to the owner, and the `key.rotate` audit entry records the admin as the actor.
- Rotation copies the expiry. If a key is about to expire, rotate it, then edit the new key's **Expires on**.

## API key deletion

Owners (and admins, for any key) delete a revoked or expired key from the console: **API keys → Delete**, then confirm. The server-side mirror is `POST /console/api/v1/keys/{id}/archive` → 204.

- Delete appears only on revoked or expired rows (including grace-expired rotated keys). Live keys keep **Revoke** as their only exit; the server refuses to archive a live key.
- There is no undo. Deleting removes the key from the console list for good, but its spend history stays in the totals: `spend_logs` rows survive and the spend view keeps bucketing them by key id. The ledger is the source of truth.

## First-run setup

While the users table is empty, `serve` generates a one-time setup token at startup and logs it once at WARN: `First-run setup: {BASE_URL}/setup?token=…`. The token lives only in memory and changes on every restart. Whoever can read the log can create the first admin, so treat the log like a secret until setup is done. `tollgate admin create` is the headless alternative.

- After the first user exists, `POST /auth/setup` returns 409 before doing anything else; the token is discarded.
- Wrong tokens are throttled per IP: 5 in 15 minutes returns 429 (`setupfail:ip:{ip}` in Redis). Setup never touches the sign-in counters (`loginfail:*`), so the setup form can't lock anyone out of signing in.

## Upgrades and migrations

The bundled `docker-compose.yml` runs the released image `ghcr.io/ckw1206/tollgate:${TOLLGATE_VERSION}` (default `latest`). Pin `TOLLGATE_VERSION` in `.env` to a release tag. To upgrade, back up, set the new tag, then:

```bash
docker compose pull tollgate && docker compose up -d tollgate
```

The version and commit are in the console footer. `docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d --build` builds from the checkout instead (image `tollgate:dev`).

Postgres 15 or later is required (the bundled compose file runs 16). Migrations are embedded in the binary and applied at startup, each in its own transaction, recorded in `schema_migrations`. A Postgres advisory lock serializes concurrent migrators, so `serve` and `admin create` started together on a fresh database don't collide. A failed migration stops startup and leaves the database at the last good version. Back up before upgrading. Rolling back to an older binary after a migration has run is not supported.

### Upgrading from v0.1.0: endpoint precedence changed

v0.1.0 sent a model to its own API base when it had one, and fell back to its credential's. Now a model with a credential always uses the credential's API base (then the provider default); a model's own API base counts only when it has no credential. Migration 007 copies a model-level endpoint onto its API-key credential only when that credential has none and all of its models agree on one, and clears model copies equal to the credential's endpoint. Any other model-level endpoint stays stored but is ignored, so that model's prompts and the credential's secret go to the credential's endpoint from the first start of the new binary. Before upgrading, list those models:

```sql
SELECT m.name, m.api_base, c.name AS credential, c.api_base AS credential_api_base
FROM models m JOIN provider_credentials c ON c.id = m.credential_id
WHERE m.api_base <> '' AND c.api_base <> '' AND m.api_base <> c.api_base;
```

Move each row's model to its own credential with that endpoint (Models → Credentials, then edit the model) before you start the new binary.

## Background jobs

Both run in-process, starting when the server starts.

| Job | Interval | What it does |
|---|---|---|
| `budget_reset` | 1 min | Resets key, group and global-cap spend whose budget period has ended. Periods are computed in the server timezone (console → Settings). |
| `spend_retention` | 24 h | Deletes `spend_logs` rows older than `SPEND_RETENTION_DAYS` (default 90). Budget counters are unaffected, and so are spend totals: the hourly rollup in `spend_hourly` is kept indefinitely, so the dashboard's charts and breakdowns still cover older ranges. Only the per-request list is limited to the retention window. The rollup starts with the upgrade that adds it (migration 014), backfilled from the logs still retained then. |

Failures log `job failed` with the job name and are retried on the next tick.

## Log messages worth alerting on

| Message | Level | Meaning |
|---|---|---|
| `spend buffer overflow; dropping oldest records` | error | Postgres has been unwritable long enough to fill the 50,000-record buffer. Spend is being lost. Fix the database. |
| `dropping unrecordable spend record` | error | One record violated a DB constraint and was skipped; the rest of its batch was saved. Usually a model or key deleted mid-flight. |
| `upstream reported no token usage; request billed $0` | warn | A provider returned success without usage. Occasional is fine. Steady for one model means that provider's usage parsing is broken. |
| `job failed` | error | A background job errored (see above). |

On shutdown (SIGTERM), the server waits up to 30 s for in-flight requests (including streams), then flushes the spend buffer. The bundled `docker-compose.yml` sets `stop_grace_period: 45s`; elsewhere set the equivalent above 30 s (`terminationGracePeriodSeconds: 45` in K8s). Docker's default of 10 s kills it mid-flush and loses that spend.

## Reverse proxy

Terminate TLS in front of Tollgate. Then:
- set `BASE_URL` to the public `https://` origin, or console logins fail the CSRF Origin check;
- set `TRUSTED_PROXIES` to the proxy's CIDR, or the audit log and login throttling see the proxy's IP for every user;
- don't buffer `text/event-stream` responses, or streaming arrives all at once (nginx: `proxy_buffering off`).

A stream that stays silent for 20 s, such as a long prefill before the first token, gets a `: keepalive` SSE comment, which clients ignore. The first one also sends the response headers, so a proxy read timeout of 30 s or more (nginx defaults to 60 s, Cloudflare allows 100 s) doesn't cut long-context requests. Once a stream has started, an upstream error arrives as an SSE `error` event and is logged with HTTP 200. Non-streaming requests send nothing until the upstream answers, so give them a proxy read timeout longer than your slowest request.
