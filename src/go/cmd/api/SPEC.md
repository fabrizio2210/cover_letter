# Backend API Specification

This file is the global index and shared contract guidance for the Go REST API service.
Detailed endpoint, model, queue, and stream contracts live in domain specifications.

> Source of truth: `main.go`, `facade/`, `domains/`, `models/models.go`, `../../internal/proto/common/common.proto`

## Subdivision Index

- Facade layer: `facade/SPEC.md`
- Auth domain: `domains/auth/SPEC.md`
- Companies domain: `domains/companies/SPEC.md`
- Identities domain: `domains/identities/SPEC.md`
- Jobs domain: `domains/jobs/SPEC.md`
- Crawls domain: `domains/crawls/SPEC.md`
- Settings domain: `domains/settings/SPEC.md`
- Alerts domain: `domains/alerts/SPEC.md`

Ownership rule:
- Endpoint implementations live under `domains/<domain>/` and are re-exported from `facade/`.

---

## 1. Runtime Architecture

| Component | Detail |
|---|---|
| Language | Go |
| HTTP framework | Gin |
| Database | MongoDB (official Go driver) |
| Cache and Queue | Redis (go-redis) |
| Auth | JWT HS256 (golang-jwt) |
| Server port | `:8080` (explicit `http.Server`: `ReadHeaderTimeout=5s`, `ReadTimeout=15s`, `WriteTimeout=30s`, `IdleTimeout=60s`, `MaxHeaderBytes=64 KiB`) |
| Metrics/health port | `METRICS_ADDR` (default `:9090`) |
| Entry point | `main.go` |

Database layout contract:
- Global database (fixed): `cover_letter_global`
- Per-user database: `cover_letter_<sub>` where `sub` is the authenticated user JWT claim

Global collections (writes require admin JWT):
- `job-descriptions`
- `companies`
- `global_settings`
- `stats`

Per-user collections:
- `identities`
- `job-preference-scores`
- `top-job-lists`
- `user_settings`
- `crawls`
- `job_alerts`
- `job_alert_snapshots`

---

## 2. Environment Variables

| Variable | Default | Required | Used by |
|---|---|---|---|
| `APP_ENV` | production behavior | No | Explicitly set `development`, `dev`, or `test` to allow weak/missing JWT secret fallback; other values enforce production secret validation |
| `JWT_SECRET` | *(none)* | Yes (production) | User JWT signing/verification, OTP MAC key derivation, and auth-guard keying; production requires >= 32 bytes and a non-placeholder value distinct from `ADMIN_JWT_SECRET` |
| `TRUSTED_PROXY_CIDRS` | *(none)* | No | Comma-separated IP/CIDR trusted reverse proxies for client-IP derivation; default trusts none |
| `AUTH_ALLOWED_EMAILS` | *(none)* | No | Comma-separated allow-list of emails permitted for OTP login (`/api/auth/otp/*`) |
| `APP_BASE_URL` | *(none)* | Yes (when `AUTH_ALLOWED_EMAILS` is non-empty) | Absolute `http(s)` base URL for magic sign-in links in OTP login emails |
| `AUTH_USERS_JSON` | *(none)* | No | Optional JSON map of normalized email addresses to passwords for dev/emergency password login (`/api/login`) |
| `ADMIN_JWT_SECRET` | *(none)* | Yes (production) | Admin JWT signing/verification; production requires >= 32 bytes and must differ from `JWT_SECRET` |
| `ADMIN_PASSWORD` | *(none)* | Yes (for admin login) | Admin login credential check |
| `MONGO_HOST` | *(none)* | Yes | `db/mongo.go` MongoDB URI |
| `REDIS_HOST` | `localhost` | No | Redis clients in handlers |
| `REDIS_PORT` | `6379` | No | Redis clients in handlers |
| `REDIS_SENTINELS` / `REDIS_MASTER_NAME` | *(none)* | No | Sentinel-backed Redis client in production |
| `CRAWLER_TRIGGER_QUEUE_NAME` | `crawler_trigger_queue` | No | Crawls domain (deduplicated priority Redis sorted set + `:meta` hash) |
| `CRAWLER_TRIGGER_QUEUE_MAX_DEPTH` | `500` | No | Crawls domain global trigger queue depth cap |
| `CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR` | `3` | No | Crawls domain per-user manual trigger hourly limit |
| `CRAWLER_MANUAL_RATE_LIMIT_PER_DAY` | `10` | No | Crawls domain per-user manual trigger daily limit |
| `CRAWLER_MAX_QUEUED_MANUAL_CRAWLS` | `2` | No | Crawls domain maximum queued manual triggers per user |
| `CRAWLER_SCHEDULER_STATUS_KEY` | `coverletter:crawler:scheduler:status` | No | Settings domain admin scheduler live status read |
| `CRAWLER_PROGRESS_CHANNEL_NAME` | `crawler_progress_channel` | No | Crawls domain SSE relay |
| `SCORING_PROGRESS_CHANNEL_NAME` | `scoring_progress_channel` | No | Crawls domain SSE relay |
| `JOB_SCORING_QUEUE_NAME` | `job_scoring_queue` | No | Jobs domain (Redis sorted set) |
| `SCORING_RATE_LIMIT_PER_HOUR` | `20` | No | Jobs domain per-user manual scoring request hourly limit |
| `SCORING_RATE_LIMIT_PER_DAY` | `100` | No | Jobs domain per-user manual scoring request daily limit |
| `CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME` | `enrichment_retiring_jobs_queue` | No | Jobs domain retirement check queue |
| `CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME` | `enrichment_heuristic_careers_queue` | No | Crawls domain heuristic careers queue depth telemetry |
| `RETIREMENT_CHECK_RATE_LIMIT_PER_HOUR` | `15` | No | Jobs domain per-user retirement-check request hourly limit |
| `RETIREMENT_CHECK_COOLDOWN_SECONDS` | `3600` | No | Jobs domain per-job retirement-check dedup/cooldown TTL |
| `JOB_UPDATE_CHANNEL_NAME` | `job_update_channel` | No | Jobs domain SSE relay |
| `MAX_IDENTITIES_PER_USER` | `10` | No | Identities domain per-user identity quota (invalid/non-positive falls back to `10`) |
| `MAX_PREFERENCES_PER_IDENTITY` | `20` | No | Identities domain preference-list cap (invalid/non-positive falls back to `20`) |
| `PREFERENCE_RESCORE_COOLDOWN_SECONDS` | `300` | No | Identities domain per-identity guidance-rescore cooldown |
| `MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE` | `100` | No | Identities domain per-update job-rescore cap |
| `MAX_PREFERENCE_RESCORE_JOBS_PER_HOUR` | `500` | No | Identities domain hourly job-rescore cap per identity |
| `EMAILS_TO_SEND_QUEUE` | `emails_to_send` | No | Auth and Settings domains outbound email queue (consumed by the SMTP emailer) |
| `EMAIL_QUEUE_MAX_DEPTH` | `500` | No | Shared email queue admission cap (`LLEN` before enqueue; invalid/non-positive falls back to `500`) |
| `EMAIL_VERIFICATION_USER_DAILY_LIMIT` | `10` | No | Settings email-verification per-user daily send limit |
| `EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS` | `300` | No | Settings email-verification per-target-email cooldown |
| `EMAIL_VERIFICATION_TARGET_DAILY_LIMIT` | `3` | No | Settings email-verification per-target-email daily send limit |
| `ALERT_DIGEST_HOUR_UTC` | `8` | No | Alerts domain `next_run_at` calculation |
| `ALERT_WEEKLY_DAY_UTC` | `1` | No | Alerts domain weekly `next_run_at` calculation (Monday=1) |
| `ALERT_MAX_TRACKED_JOBS` | `500` | No | Alerts domain maximum tracked jobs persisted per alert snapshot (invalid/non-positive falls back to `500`) |
| `ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE` | `10` | No | Alerts domain per-user snapshot-scan rate limit per minute |
| `ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY` | `100` | No | Alerts domain per-user snapshot-scan rate limit per day |
| `API_RATE_LIMIT_AUTH_PER_MINUTE` | `30` | No | Shared API middleware per-IP auth endpoint limit |
| `API_RATE_LIMIT_READ_PER_MINUTE` | `120` | No | Shared API middleware per-user/read limit |
| `API_RATE_LIMIT_WRITE_PER_MINUTE` | `60` | No | Shared API middleware per-user/write limit |
| `API_RATE_LIMIT_SEARCH_PER_MINUTE` | `30` | No | Shared API middleware per-user expensive-search limit |
| `API_RATE_LIMIT_ASYNC_PER_MINUTE` | `20` | No | Shared API middleware per-user async-trigger limit |
| `API_RATE_LIMIT_IP_PER_MINUTE` | `300` | No | Shared API middleware broad authenticated per-IP safety limit |
| `METRICS_ADDR` | `:9090` | No | Internal `/metrics`, `/healthz`, `/readyz` server bind address |
| `APP_VERSION` | `dev` | No | Value exported in `coverletter_build_info` |
| `SERVICE_NAME` | `api` | No | Default service label |

### Metrics and health endpoint

The API exposes an internal observability server (not routed through Traefik):

- `GET /metrics` — Prometheus text exposition with HTTP RED metrics, readiness/dependency gauges, queue depths/ages, active crawls, and scheduler heartbeat/status gauges.
- `GET /healthz` — process liveness.
- `GET /readyz` — Mongo/Redis dependency check returning 200 or 503.
- Incoming `X-Request-ID` is accepted only when it is `1..64` characters of safe ASCII `[A-Za-z0-9._:-]`; invalid, control-character, non-ASCII, or oversized values are replaced with a generated safe ID before being stored/echoed.
- Route labels use normalized Gin route templates; status is grouped by class. Auth failures are counted without user identifiers.
- Metric details and naming rules are owned by `docs/observability/SPEC.md`.

---

## 3. Shared API Conventions

Base path prefix: `/api`

- All request bodies are JSON (`Content-Type: application/json`).
- Shared Redis-backed API rate limiting applies tiered fixed windows (`auth`, `read`, `write`, `search`, `async`) with a broad authenticated per-IP safety cap; denied requests return `429` with `Retry-After` and `retry_after_seconds`, and Redis failures fail open. Rate-limit keys carry 60s TTLs and never contain raw IP addresses.
- Request bodies are bounded by `http.MaxBytesReader`: `256 KiB` default and `16 KiB` for `/api/login`, `/api/admin/login`, `/api/auth/*`, and `/api/settings/email/verify`; oversized bodies return `413 Request Entity Too Large`.
- The explicit HTTP server has read-header/read/write/idle timeouts and a `64 KiB` header cap; SSE stream handlers clear write deadlines with `http.ResponseController` so long-lived streams remain compatible with the global write timeout.
- Production Traefik edge guardrails apply general API rate limiting, per-client in-flight request limits, and `256 KiB` request-body buffering to the API router, with login routes inheriting these plus the stricter login throttle. Edge source-IP strategy is configured for the direct Traefik exposure (no trusted upstream proxy) to prevent XFF spoofing.
- `200` for successful non-create operations.
- `201` for create operations.
- `202` for accepted asynchronous operations.
- `404` when `:id` targets are not found.
- `409` for identity-scoped crawl trigger conflicts.
- Long-lived progress subscriptions use `text/event-stream`.
- Aggregation responses may embed lookup results (such as `company_info`).

Proto-first implementation rules:
- `common.proto` is the canonical schema for API wire fields and Mongo field tags via generated structs.
- If an endpoint body mirrors a model, handlers must bind directly to `models.<Type>`.
- Avoid custom DTOs that duplicate proto-defined fields; this causes JSON/BSON drift.
- If a payload field is missing from proto, update `common.proto` and regenerate before handler-local schema changes.

Queue contract rule:
- Async queue payloads that are user-scoped must include `user_id` and workers must derive per-user DB name from that field.
- No user-controlled field may override per-user DB derivation from authenticated identity.
- Scoring payloads for `job_scoring_queue` must include `identity_id`.
- `crawler_trigger_queue` is a deduplicated priority Redis sorted set (`ZSET`) paired with `<queue>:meta` hash: member is canonical compact sorted-key JSON `{"identity_id":"...","user_id":"..."}`, manual triggers use score `now_ms` and scheduled triggers use `1_000_000_000_000_000 + now_ms` so manual triggers jump ahead of queued scheduled triggers; queue depth uses `ZCARD`.
- `job_scoring_queue` is a Redis sorted set, not a list. Producers canonicalize the payload to compact sorted-key JSON and enqueue with `ZADD NX` using the enqueue timestamp in Unix milliseconds as score; consumers pop with `BZPOPMIN`; queue depth uses `ZCARD`.
- Identical scoring messages already waiting in the sorted set are deduplicated by `ZADD NX` and do not change queue order. Duplicates are eligible again after being popped.
- The SMTP emailer queue is transport-only and does not access per-user databases; its generic envelope contract is defined in `../emailer/SPEC.md`.

Timestamp format used across domains:

```json
{ "seconds": 1711234567, "nanos": 0 }
```

---

## 4. Authentication Summary

User flows:
- **Primary (Email OTP & Magic Link)**: `POST /api/auth/otp/request`, `POST /api/auth/otp/verify`, and `POST /api/auth/otp/verify-link` authenticate emails permitted by `AUTH_ALLOWED_EMAILS` using single-use, HMAC-protected Redis challenges and asynchronous `otp` emails on `emails_to_send` containing both a magic link (`APP_BASE_URL`) and a fallback 6-digit code. Successful OTP login seeds `user_settings` with the verified email on a best-effort basis when no email is currently saved.
- **Fallback (Email & Password)**: `POST /api/login` authenticates `{ email, password }` against the optional `AUTH_USERS_JSON` map (for development and emergencies) and issues a user JWT with `sub` and `exp`. Returns `403` when `AUTH_USERS_JSON` is unset/empty, `500 Configuration error` when malformed, `401 Unauthorized` when email is unknown or password is wrong, and `429` with `Retry-After` when account/IP Redis lockouts are active. Lockout checks fail open if Redis is unavailable.
- **Auth config**: `GET /api/auth/config` reports `{ "password_login_enabled": bool }` so the frontend conditionally displays the password-login fallback.
- User `sub` is always derived as a deterministic hash of the normalized (trimmed, lowercased) email address (SHA-256 first 16 bytes, lowercase hex).
- Middleware requires HS256, a non-empty string `sub`, and a valid `exp`, validating with `JWT_SECRET` before extracting `sub` into request context.
- Per-user DB name is derived from `sub` as `cover_letter_<sub>`.

Admin flow:
- Admin login endpoint issues JWT with `sub`, `role = "admin"`, and `exp`; failed attempts use per-IP and global Redis lockouts (`429` with `Retry-After`) that fail open if Redis is unavailable.
- Admin middleware requires HS256, a non-empty `sub`, a valid `exp`, and `role == "admin"`, validating with `ADMIN_JWT_SECRET`.
- Routes under `/api/admin/*` require `role == "admin"`.
- Global collection mutations (`POST/PUT/DELETE /api/admin/companies*` and `/api/admin/job-descriptions*`) are admin-only. Regular user JWTs may only read `/api/companies` and `/api/job-descriptions`.

Full login contract lives in `domains/auth/SPEC.md`.

---

## 5. Contract Ownership Matrix

### Models

- Company model: `domains/companies/SPEC.md`
- Identity and IdentityPreference models: `domains/identities/SPEC.md`
- JobDescription and JobPreferenceScore models: `domains/jobs/SPEC.md`
- UserSettings model: `domains/settings/SPEC.md`

### HTTP Endpoints

- Auth endpoints: `domains/auth/SPEC.md`
- Companies endpoints: `domains/companies/SPEC.md`
- Identities endpoints: `domains/identities/SPEC.md`
- Job and scoring endpoints: `domains/jobs/SPEC.md`
- Crawl and progress endpoints: `domains/crawls/SPEC.md`
- User and admin settings endpoints: `domains/settings/SPEC.md`
- Job alerts endpoints: `domains/alerts/SPEC.md`

### Queues and Streams

- `emails_to_send`: `../emailer/SPEC.md` (login OTP/magic links, saved-email verification OTPs, and job alert digests)
- `job_scoring_queue` (Redis sorted set): `domains/jobs/SPEC.md`
- `enrichment_retiring_jobs_queue`: `domains/jobs/SPEC.md` and `../alerter/SPEC.md`
- `job_update_channel`: `domains/jobs/SPEC.md`
- `crawler_trigger_queue` (deduplicated priority Redis sorted set + `:meta` hash): `domains/crawls/SPEC.md`
- `crawler_progress_channel`: `domains/crawls/SPEC.md`
- `scoring_progress_channel`: `domains/crawls/SPEC.md`

---

## 5.1 Job Alerts Integration

- Alerts CRUD lives under `domains/alerts/` with routes `/api/job-alerts` and `/api/job-alerts/:id`.
- Creating alerts requires a verified email in per-user `user_settings`; enabling a paused alert re-checks verification.
- Alerts store lean documents in `job_alerts` and tracked job snapshots in `job_alert_snapshots`.
- Alert evaluation is performed by the dedicated Go worker specified in `../alerter/SPEC.md`, sharing `src/go/internal/jobfilter` with Job Discovery.
- Deleting an identity removes its scoped alerts and snapshots through the cleanup hook wired in `main.go`.
- Digest emails use the shared `EMAILS_TO_SEND_QUEUE` envelope with `type: "job_notification"`.

---

## 6. Out Of Scope

The following service exists as an empty stub and is not implemented yet:

- `src/go/cmd/authentication/`

The SMTP emailer worker is specified in [SMTP Emailer Specification](../emailer/SPEC.md). For worker-level Python behavior, refer to Python service spec files.
