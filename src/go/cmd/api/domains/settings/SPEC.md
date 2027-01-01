# Settings Domain Specification

This file is the authoritative reference for user-scoped settings, email-verification, and admin global settings handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned user endpoints (require user JWT via `JWT_SECRET`):
- GET /api/settings
- PUT /api/settings/email
- DELETE /api/settings/email
- POST /api/settings/email/verification-code
- POST /api/settings/email/verify

Owned admin endpoints (require admin JWT via `ADMIN_JWT_SECRET`, `role == "admin"`):
- GET /api/admin/settings/scheduler
- PUT /api/admin/settings/scheduler

Email-based login endpoints (owned by `domains/auth`), cross-user email uniqueness, and job-notification producers are out of scope.

## Storage Contract

Per-user database: `cover_letter_<sub>`, where `sub` is the authenticated user JWT claim.

Collection: `user_settings`

Singleton document:

```json
{
  "_id": "default",
  "email": "owner@example.com",
  "email_verified": false,
  "created_at": { "seconds": 1798626600, "nanos": 0 },
  "updated_at": { "seconds": 1798626600, "nanos": 0 }
}
```

- `email_verified_at` is present only while the current address is verified.
- A missing document represents default settings and is not created by `GET`.
- Changing the email, or removing it, resets `email_verified` to `false` and removes `email_verified_at`.
- Saving the same normalized email is a no-op that preserves verification state and timestamps.
- `email_verified`, `email_verified_at`, `created_at`, and `updated_at` are server-managed.
- Successful verification sets `email_verified=true`, sets `email_verified_at`, and updates `updated_at` while preserving `email` and `created_at`.
- On successful OTP login (`domains/auth`), if the singleton document is missing or has `email=""`, `domains/auth` may auto-seed `email`, `email_verified=true`, `email_verified_at`, `created_at` (on insert), and `updated_at` on a best-effort basis; any already-saved non-empty email is never overwritten by login.
- Email save/delete never call Redis; outstanding codes become unusable through email binding and the conditional verification update.

Temporary verification state is stored only in Redis and is described below.

## Model Contract

Canonical wire messages in `common.proto`:

- `UserSettings` — settings resource.
- `UpdateUserSettingsEmailRequest` — `{ "email": "string" }`.
- `VerifyEmailCodeRequest` — `{ "code": "string" }`.
- `EmailVerificationCodeResponse` — `resend_after_seconds`, `expires_in_seconds`, `verification_pending`.

`UserSettings` fields:

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `email` | `email` | `string` | Normalized address; empty string when unset |
| `email_verified` | `email_verified` | `boolean` | Server-managed |
| `email_verified_at` | `email_verified_at` | timestamp or `null` | Present only when verified |
| `created_at` | `created_at` | timestamp or `null` | Set on first write |
| `updated_at` | `updated_at` | timestamp or `null` | Updated when email content or verification changes |

Responses explicitly include all five keys, with `null` for unset timestamps. Timestamp JSON uses the shared `{ "seconds": ..., "nanos": ... }` format.

## Email Validation

The server trims and lowercases submitted addresses before validation.

Rejected with `400`:
- missing, empty, or whitespace-only email;
- malformed addresses, display-name forms, or multiple addresses;
- addresses longer than 254 characters;
- local parts longer than 64 characters.

## HTTP Contract

All endpoints require a valid user JWT. The database and Redis scope derive from JWT `sub`; there is no user or database identifier in the request. Missing user context returns `401`.

### GET /api/settings

Returns current settings, or defaults when no document exists.

Response `200`:

```json
{
  "email": "",
  "email_verified": false,
  "email_verified_at": null,
  "created_at": null,
  "updated_at": null
}
```

### PUT /api/settings/email

Request:

```json
{ "email": "Owner@Example.COM" }
```

Sets or changes the email, stores it normalized, and returns the resulting settings.

Response `200`: `UserSettings`.

- New address: `email_verified=false`, `email_verified_at=null`, `updated_at` set; `created_at` is set on first creation.
- Same normalized address: existing settings are returned unchanged without a write.
- Different address: verification state is reset atomically with the email update.

Errors:
- `400` malformed JSON or invalid address.
- `500` storage failure.

### DELETE /api/settings/email

Removes the email and resets verification state while keeping the singleton document. Idempotent: a missing document or already-empty email returns current/default settings without a write.

Response `200`: resulting `UserSettings` with `email=""` and `email_verified=false`.

Errors:
- `500` storage failure.

### POST /api/settings/email/verification-code

No request body. Sends a code to the currently saved normalized email; the client cannot choose the recipient.

Preconditions:
- saved email exists;
- saved email is not already verified.

Response `202`:

```json
{
  "resend_after_seconds": 60,
  "expires_in_seconds": 600,
  "verification_pending": true
}
```

`202` means the OTP envelope was queued on Redis, not that SMTP delivered it. The plaintext code is never returned by the HTTP API.

Errors:
- `409` no saved email or email already verified.
- `429` resend cooldown or send limit:
  - user cooldown returns `"Please wait before requesting another code"`;
  - hourly/daily user limits and per-target-email cooldown/daily limits return the generic `"Too many verification emails requested. Try again later"` so target-email state is not disclosed:
  ```json
  {
    "error": "Please wait before requesting another code",
    "retry_after_seconds": 45,
    "verification_pending": true
  }
  ```
  `verification_pending` reports whether an active challenge exists. During cooldown it lets the client reopen code entry for the already-sent code instead of losing it on page reload.
- `503` Redis unavailable or email queue enqueue failed. A failed enqueue rolls back the staged challenge, cooldown, and send count on a best-effort basis.

### POST /api/settings/email/verify

Request:

```json
{ "code": "042137" }
```

The code is trimmed and must contain exactly six ASCII digits.

Success flow:
1. Atomically reserve one attempt for the user's active challenge.
2. Verify the challenge email digest matches the currently saved email.
3. Compare the submitted code against the keyed code MAC in constant time.
4. Conditionally update the settings document with filter `{_id:"default", email:<current>, email_verified:false}`, setting `email_verified=true`, `email_verified_at`, and `updated_at`.
5. Best-effort delete the challenge and cooldown when the challenge ID matches; cleanup failure does not undo a successful verification because subsequent checks reject already-verified settings.

Response `200`: updated `UserSettings` with `email_verified=true`.

Errors:
- `400` malformed JSON or code format; missing, expired, replaced, or incorrect code returns `{ "error": "Invalid or expired verification code" }`.
- `409` no saved email, already verified, or saved email changed before the conditional update.
- `429` attempt limit exhausted: `{ "error": "Too many attempts. Request a new code." }`. The exhausted challenge and cooldown are removed so a new code can be requested immediately.
- `500` settings load or update failure.
- `503` Redis unavailable.

Client-supplied email or verification fields in the verify body are ignored.

## Redis Verification State

Key prefix: `coverletter:email-verification:`

Keys (scoped by user `sub`):
- `challenge:<sub>` — hash with `challenge_id`, `email_digest`, `code_mac`, `attempts`; TTL 10 minutes.
- `cooldown:<sub>` — value is the challenge ID; TTL 60 seconds.
- `sends:<sub>` — hourly send counter; TTL one hour from the first successful send reservation.
- `daily:<sub>` — daily send counter; TTL 24 hours from the first successful send reservation.
- `target-cooldown:<target_digest>` — value is the challenge ID; TTL `EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS` (default 300 seconds).
- `target-daily:<target_digest>` — per-target-email daily send counter; TTL 24 hours from the first successful send reservation.

`target_digest = HMAC-SHA256(verification_key, domain="email-target", normalized_email)` is shared across users and never exposes the raw email address. `email_digest` remains user-scoped.

Limits:
- code length: 6 digits, uniformly generated with `crypto/rand` and zero-padded;
- code lifetime: 10 minutes;
- resend cooldown: 60 seconds;
- maximum attempts per code: 5;
- maximum sends per user per fixed hour: 5;
- maximum sends per user per fixed UTC day: `EMAIL_VERIFICATION_USER_DAILY_LIMIT` (default 10);
- per-target-email cooldown: `EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS` (default 300 seconds);
- maximum sends per target email per fixed UTC day: `EMAIL_VERIFICATION_TARGET_DAILY_LIMIT` (default 3).

Environment variables (safe fallback to defaults when invalid):
- `EMAIL_VERIFICATION_USER_DAILY_LIMIT` (default `10`);
- `EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS` (default `300`);
- `EMAIL_VERIFICATION_TARGET_DAILY_LIMIT` (default `3`).

Security properties:
- Redis stores no plaintext OTP and no raw email address.
- `email_digest = HMAC-SHA256(key, domain, sub, email)`.
- `code_mac = HMAC-SHA256(key, domain, sub, challenge_id, email_digest, code)`.
- The MAC key is derived from `JWT_SECRET` with domain separation. Rotating `JWT_SECRET` invalidates outstanding codes.
- MAC comparison uses constant-time comparison.
- Codes, MACs, and raw email addresses are never logged.
- Redis Lua scripts perform send admission/replacement (including user hourly/daily and shared target cooldown/daily gates), rollback (restoring all counters and target cooldown), attempt reservation, and compare-and-delete atomically across API replicas.
- Reserving an attempt happens before comparison; a correct code at the maximum attempt count still succeeds, while an incorrect maximum attempt exhausts the challenge.
- A newer resend replaces the old challenge and attempt count. A late-delivered older email therefore contains an unusable code.
- Store failures never write verification fields to MongoDB.

## Outbound Email

The verification email uses the existing generic `otp` envelope on `EMAILS_TO_SEND_QUEUE` (default `emails_to_send`) via the shared `emailqueue.RedisQueue`. Enqueueing is capped by `EMAIL_QUEUE_MAX_DEPTH` (default `500`) using an atomic Redis `LLEN` check; when full, the challenge is rolled back and the endpoint returns `503`.

Producer envelope fields:
- `id`: `email-verification-<challenge_id>`;
- `type`: `otp`;
- `to`: saved normalized email;
- `subject`: server-owned verification subject;
- `html` and `text`: server-owned message containing the code and its expiry.

The API sets no `user_id` because the emailer is transport-only. Delivery is at-least-once and asynchronous: duplicate messages are possible, and queue delay consumes part of the code TTL. The API returns `202` after enqueue and exposes no delivery receipt.

## Admin Settings — Crawler Scheduler

Admin-scoped global configuration is strictly isolated from per-user `user_settings`. All `/api/admin/settings/*` endpoints require a valid admin JWT verified with `ADMIN_JWT_SECRET` and `role == "admin"` (missing/invalid admin token returns `401`/`403`).

### Storage Contract

Global database: `cover_letter_global` (configured `DB_NAME`)

Collection: `global_settings`

Singleton document (`_id: "crawler_scheduler"`):

```json
{
  "_id": "crawler_scheduler",
  "scheduled_crawl_enabled": true,
  "updated_at": { "seconds": 1798626600, "nanos": 0 }
}
```

- A missing document or missing `scheduled_crawl_enabled` field defaults to `scheduled_crawl_enabled: true` and is not created by `GET`.
- Cron cadence (`CRAWLER_SCHEDULER_CRON`) is environment-driven and read-only in this API; admin settings only toggle `scheduled_crawl_enabled`.
- Precedence rule: when the scheduler container runs with `CRAWLER_SCHEDULER_ENABLED=0`, the environment kill-switch overrides any saved admin setting. Saving `scheduled_crawl_enabled: true` persists the admin preference in MongoDB while the response surfaces `env_override_active: true` and `effective_enabled: false`.

### Live Status Integration (Redis)

`GET /api/admin/settings/scheduler` and `PUT /api/admin/settings/scheduler` enrich the persisted MongoDB setting with live operational state read from Redis:

- `CRAWLER_SCHEDULER_STATUS_KEY` (default `coverletter:crawler:scheduler:status`): JSON heartbeat/status written by `web_crawler/scheduler` with TTL `3 * heartbeat_interval`. If missing/expired, `scheduler_online` is `false` and heartbeat-derived fields (`env_enabled`, `cron`, `running`, `heartbeat_at`, `next_tick_at`, `last_tick_at`, `last_tick_summary`) are `null` (and `effective_enabled` is `false`).
- `CRAWLER_TRIGGER_QUEUE_NAME` (`ZCARD`): reported as `queued_triggers`.
- `coverletter:crawler:active_runs` (`HLEN` / active non-expired count): reported as `active_runs`.

If Redis is unavailable, `GET` still returns the persisted `scheduled_crawl_enabled` and `updated_at` with `scheduler_online: false`, `effective_enabled: false`, and `null` live fields (logging the Redis error rather than failing the admin read).

### Model Contract

Canonical wire messages in `common.proto`:
- `UpdateCrawlerSchedulerSettingsRequest` — `{ "scheduled_crawl_enabled": bool }`
- `CrawlerSchedulerTickSummary` — tick count breakdown (`status`, `scanned_databases`, `scanned_identities`, `enqueued`, `skipped_disabled`, `skipped_no_roles`, `skipped_already_running`, `skipped_already_queued`, `skipped_invalid`, `errors`)
- `CrawlerSchedulerStatusResponse` — combined admin setting and live status payload

### HTTP Contract

#### GET /api/admin/settings/scheduler

Returns the saved global admin setting merged with live Redis scheduler status.

Response `200`:

```json
{
  "scheduled_crawl_enabled": true,
  "env_enabled": true,
  "effective_enabled": true,
  "env_override_active": false,
  "scheduler_online": true,
  "cron": "0 */6 * * *",
  "running": false,
  "heartbeat_at": { "seconds": 1711234567, "nanos": 0 },
  "next_tick_at": { "seconds": 1711245600, "nanos": 0 },
  "last_tick_at": { "seconds": 1711224000, "nanos": 0 },
  "last_tick_summary": {
    "status": "completed",
    "scanned_databases": 3,
    "scanned_identities": 7,
    "enqueued": 4,
    "skipped_disabled": 1,
    "skipped_no_roles": 1,
    "skipped_already_running": 1,
    "skipped_already_queued": 0,
    "skipped_invalid": 0,
    "errors": 0
  },
  "queued_triggers": 0,
  "active_runs": 1,
  "updated_at": { "seconds": 1711200000, "nanos": 0 }
}
```

Field derivation rules:
- `scheduled_crawl_enabled`: persisted admin boolean (`true` if document absent).
- `env_enabled`: boolean from Redis status key, or `null` when `scheduler_online` is `false`.
- `env_override_active`: `true` when `env_enabled == false`, otherwise `false`.
- `effective_enabled`: `true` only when `scheduler_online == true && env_enabled == true && scheduled_crawl_enabled == true`.

#### PUT /api/admin/settings/scheduler

Request:

```json
{ "scheduled_crawl_enabled": false }
```

Upserts `_id: "crawler_scheduler"` in `cover_letter_global.global_settings` with `scheduled_crawl_enabled` and `updated_at`, then returns the full `GET /api/admin/settings/scheduler` response shape (`200`).

Errors:
- `400` malformed JSON or missing boolean `scheduled_crawl_enabled`.
- `401`/`403` missing or non-admin JWT.
- `500` MongoDB write failure.

## Explicitly Out Of Scope

- Email-based login or OTP authentication endpoints (owned by `domains/auth/SPEC.md`).
- Cross-user email uniqueness.
- Delivery receipts or SMTP status tracking in the API.
- Priority queues for OTP delivery.
- Editing `CRAWLER_SCHEDULER_CRON` via HTTP API (cron cadence remains env-driven).
