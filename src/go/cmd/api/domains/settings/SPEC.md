# Settings Domain Specification

This file is the authoritative reference for user-scoped settings and email-verification handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints:
- GET /api/settings
- PUT /api/settings/email
- DELETE /api/settings/email
- POST /api/settings/email/verification-code
- POST /api/settings/email/verify

Email-based login, cross-user email uniqueness, and job-notification producers are out of scope.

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
- `429` resend cooldown or hourly limit:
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

Limits:
- code length: 6 digits, uniformly generated with `crypto/rand` and zero-padded;
- code lifetime: 10 minutes;
- resend cooldown: 60 seconds;
- maximum attempts per code: 5;
- maximum sends per user per fixed hour: 5.

Security properties:
- Redis stores no plaintext OTP and no raw email address.
- `email_digest = HMAC-SHA256(key, domain, sub, email)`.
- `code_mac = HMAC-SHA256(key, domain, sub, challenge_id, email_digest, code)`.
- The MAC key is derived from `JWT_SECRET` with domain separation. Rotating `JWT_SECRET` invalidates outstanding codes.
- MAC comparison uses constant-time comparison.
- Codes, MACs, and raw email addresses are never logged.
- Redis Lua scripts perform send admission/replacement, rollback, attempt reservation, and compare-and-delete atomically across API replicas.
- Reserving an attempt happens before comparison; a correct code at the maximum attempt count still succeeds, while an incorrect maximum attempt exhausts the challenge.
- A newer resend replaces the old challenge and attempt count. A late-delivered older email therefore contains an unusable code.
- Store failures never write verification fields to MongoDB.

## Outbound Email

The verification email uses the existing generic `otp` envelope on `EMAILS_TO_SEND_QUEUE` (default `emails_to_send`) via `RPUSH`, consumed by the SMTP emailer.

Producer envelope fields:
- `id`: `email-verification-<challenge_id>`;
- `type`: `otp`;
- `to`: saved normalized email;
- `subject`: server-owned verification subject;
- `html` and `text`: server-owned message containing the code and its expiry.

The API sets no `user_id` because the emailer is transport-only. Delivery is at-least-once and asynchronous: duplicate messages are possible, and queue delay consumes part of the code TTL. The API returns `202` after enqueue and exposes no delivery receipt.

## Explicitly Out Of Scope

- Email-based login or OTP authentication.
- Cross-user email uniqueness.
- Delivery receipts or SMTP status tracking in the API.
- Priority queues for OTP delivery.
