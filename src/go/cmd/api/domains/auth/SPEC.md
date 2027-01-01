# Auth Domain Specification

This file is the authoritative reference for auth handlers under this domain slice.

> Parent index: `../../SPEC.md`

## Scope

Owned public endpoints:
- `GET /api/auth/config`
- `POST /api/auth/otp/request`
- `POST /api/auth/otp/verify`
- `POST /api/auth/otp/verify-link`
- `POST /api/login`
- `POST /api/admin/login`

Out of scope:
- JWT middleware validation for protected endpoints (owned by `middleware` package)
- Saved notification-email edits and re-verification UI (owned by `domains/settings`)
- SMTP transport and retry behavior (owned by `../../emailer/SPEC.md`)

---

## Runtime Contract

- Token algorithm: HS256
- Token expiry claim: `exp = now + 24h`

JWT claim contracts:
- User token (`POST /api/auth/otp/verify`, `POST /api/auth/otp/verify-link`, `POST /api/login`) includes `sub` and `exp`.
- Admin token (`POST /api/admin/login`) includes `sub`, `role = "admin"`, and `exp`.

Signing secrets:
- User token signing, verification, and login OTP MAC key derivation use `JWT_SECRET`.
- Admin token signing and verification use `ADMIN_JWT_SECRET`.

Canonical user `sub` contract:
- `sub` is always derived deterministically from the normalized (trimmed, lowercased) email address: first 16 bytes of `SHA-256(normalized_email)` encoded as lowercase hex (32 characters).
- Both OTP login and password login derive `sub` with this exact function, ensuring identical per-user DB scoping (`cover_letter_<sub>`) without exposing raw emails in database names.

---

## Environment Configuration

| Variable | Required | Behavior |
|---|---|---|
| `APP_ENV` | No (default production behavior) | Only `development`, `dev`, or `test` enable weak/missing-secret fallback. Any other value keeps production validation |
| `JWT_SECRET` | Yes in production | Signs/verifies user JWTs, derives the login OTP HMAC key, and keys auth-guard Redis identifiers. Production requires at least 32 bytes, a non-placeholder value, and a value distinct from `ADMIN_JWT_SECRET` |
| `ADMIN_JWT_SECRET` | Yes in production | Signs/verifies admin JWTs. Production requires at least 32 bytes, a non-placeholder value, and a value distinct from `JWT_SECRET` |
| `TRUSTED_PROXY_CIDRS` | No (default trusts no proxies) | Comma-separated IP/CIDR allow-list for trusted reverse proxies. Used to derive the client IP for per-IP login and OTP limits; forwarded headers from untrusted peers are ignored |
| `AUTH_ALLOWED_EMAILS` | No | Comma-separated list of authorized emails for OTP login. Entries are trimmed and lowercased; empty entries are ignored. When unset or empty, no emails are authorized for OTP login |
| `APP_BASE_URL` | Yes (when `AUTH_ALLOWED_EMAILS` is non-empty) | Absolute `http(s)` base URL (trailing slash stripped) used to construct magic sign-in links (`${APP_BASE_URL}/login/verify?token=<token>`) |
| `AUTH_USERS_JSON` | No | Optional JSON object mapping email addresses to passwords (e.g. `{ "alice@example.com": "pw1" }`) for dev/emergency password login. Keys are trimmed and lowercased on load. When unset, empty, or `{}` (empty object), password login is disabled |
| `EMAILS_TO_SEND_QUEUE` | No (default `emails_to_send`) | Redis list where `otp` login email envelopes are enqueued via `RPUSH` |
| `ADMIN_JWT_SECRET` | Yes | Signs/verifies admin JWTs |
| `ADMIN_PASSWORD` | Yes (for admin login) | Admin login credential check |

---

## Email Normalization and Validation

All user login endpoints trim whitespace and lowercase submitted email addresses before validation.

Rejected with `400`:
- missing, empty, or whitespace-only email;
- malformed addresses, display-name forms, or multiple addresses;
- addresses longer than 254 characters;
- local parts longer than 64 characters.

Validation rules match `domains/settings/SPEC.md` and should share the same validator helper.

---

## Model Contract (`common.proto`)

Canonical wire messages defined in `src/go/internal/proto/common/common.proto` (per the API proto-first rule):
- `AuthConfigResponse` — `{ "password_login_enabled": bool }`
- `AuthOTPRequest` — `{ "email": "string" }`
- `AuthOTPRequestResponse` — `{ "resend_after_seconds": int32, "expires_in_seconds": int32 }`
- `AuthOTPVerifyCodeRequest` — `{ "email": "string", "code": "string" }`
- `AuthOTPVerifyLinkRequest` — `{ "token": "string" }`
- `PasswordLoginRequest` — `{ "email": "string", "password": "string" }`
- `AuthTokenResponse` — `{ "token": "string" }`

---

## HTTP Endpoints

### `GET /api/auth/config`

Reports public auth capabilities so the frontend knows whether to expose the password-login fallback.

Success response (`200`):
```json
{ "password_login_enabled": true }
```

Rules:
- `password_login_enabled` is `true` only when `AUTH_USERS_JSON` is non-empty, valid JSON, and contains at least one credential entry.
- Never exposes emails, credentials, allow-list contents, or configuration errors.

---

### `POST /api/auth/otp/request`

Requests a sign-in email containing both a one-click magic link and a fallback 6-digit code.

Request:
```json
{ "email": "Owner@Example.COM" }
```

Success response (`202`):
```json
{
  "resend_after_seconds": 60,
  "expires_in_seconds": 600
}
```

Anti-enumeration and flow rules:
1. Validate JSON and email format; return `400` on invalid request or invalid email.
2. Compute `email_digest = HMAC-SHA256(key, "email", normalized_email)` and enforce the per-email cooldown (60 seconds) and hourly send cap (5 sends/hour) identically for all syntactically valid emails—allow-listed or not—so repeated requests cannot distinguish allow-listed addresses.
3. If `normalized_email` is **not** in `AUTH_ALLOWED_EMAILS`:
   - Do not create a challenge and do not enqueue an email.
   - Return the exact same `202` payload as an allow-listed address.
4. If `normalized_email` **is** in `AUTH_ALLOWED_EMAILS`:
   - Validate that `APP_BASE_URL` is a valid absolute `http`/`https` URL; if missing or invalid, return `500` `{ "error": "Configuration error" }` (without leaving a stuck cooldown/send count).
   - Generate a random `challenge_id` (16 random bytes, hex), a 6-digit zero-padded code (`crypto/rand`), and a 32-byte random magic-link token (`crypto/rand`, base64url without padding).
   - Atomically stage the challenge, link reverse-index, cooldown, and hourly send counter in Redis via Lua (replacing any prior challenge and deleting the prior link reverse-index).
   - Enqueue the `otp` email envelope onto `EMAILS_TO_SEND_QUEUE` via `RPUSH`.
   - If Redis enqueue fails, roll back the staged challenge, link index, cooldown, and send count on a best-effort basis and return `503`.
   - Return `202`.

The plaintext code and magic-link token are never returned by the HTTP API.

Errors:
- `400` with `{ "error": "Invalid request" }` or `{ "error": "Invalid email address" }`.
- `429` during resend cooldown or hourly send limit:
  ```json
  {
    "error": "Please wait before requesting another sign-in email",
    "retry_after_seconds": 45
  }
  ```
- `500` with `{ "error": "Configuration error" }` when `APP_BASE_URL` is missing/invalid for an allow-listed request.
- `503` with `{ "error": "Authentication service temporarily unavailable" }` when Redis or email enqueue fails.

---

### `POST /api/auth/otp/verify`

Verifies a 6-digit fallback code entered manually on `/login` and issues a user JWT.

Request:
```json
{ "email": "owner@example.com", "code": "042137" }
```

Success response (`200`):
```json
{ "token": "<jwt>" }
```

Rules:
1. Validate JSON, normalize/validate `email`, trim `code`, and require exactly 6 ASCII digits; otherwise return `400`.
2. Atomically reserve one attempt on `challenge:<email_digest>` via Lua:
   - Missing or expired challenge returns `400` `{ "error": "Invalid or expired sign-in code" }`.
   - If the attempt limit (5) is already reached, the Lua script deletes the challenge, its link reverse-index, and cooldown, and the handler returns `429` `{ "error": "Too many attempts. Request a new sign-in email." }`.
3. Verify `code_mac` in constant time and confirm `normalized_email` is still present in `AUTH_ALLOWED_EMAILS`:
   - On mismatch (or removed from allow-list): if this was the 5th attempt, delete the challenge, its link reverse-index, and cooldown and return `429` `{ "error": "Too many attempts. Request a new sign-in email." }`; otherwise return `400` `{ "error": "Invalid or expired sign-in code" }`.
4. On match:
   - Atomically consume (compare-and-delete by `challenge_id`) the challenge, its link reverse-index, and cooldown so neither the code nor the magic link can be reused.
   - Perform best-effort `user_settings` verified-email seeding (see below).
   - Sign and return the user JWT (`200`).

Errors:
- `400` malformed request, invalid email/code format, or `{ "error": "Invalid or expired sign-in code" }`.
- `429` `{ "error": "Too many attempts. Request a new sign-in email." }`.
- `500` `{ "error": "Token error" }` if JWT signing fails.
- `503` `{ "error": "Authentication service temporarily unavailable" }` if Redis is unavailable.

---

### `POST /api/auth/otp/verify-link`

Redeems a one-click magic-link token sent via `POST` from the frontend `/login/verify` route and issues a user JWT.

Request:
```json
{ "token": "<opaque-base64url-token>" }
```

Success response (`200`):
```json
{ "token": "<jwt>" }
```

Rules:
1. Validate JSON and require a non-empty trimmed token (bounded length, e.g. `<= 128` chars); otherwise return `400` `{ "error": "Invalid or expired sign-in link" }`.
2. Compute `link_token_digest = HMAC-SHA256(key, "link", token)` and atomically redeem via Lua:
   - Look up `link:<link_token_digest>` → `<email_digest>:<challenge_id>`.
   - Load `challenge:<email_digest>`, verify `challenge_id` and `link_token_digest` match.
   - Delete `challenge:<email_digest>`, `link:<link_token_digest>`, and `cooldown:<email_digest>` atomically so neither the link nor the 6-digit code can be reused.
   - Return the stored `sub` from the challenge.
3. If the link index or matching challenge is absent/expired/replaced, return `400` `{ "error": "Invalid or expired sign-in link" }`.
4. Resolve `sub` against the in-memory `sub -> normalized_email` map derived from `AUTH_ALLOWED_EMAILS`. If `sub` is no longer in the allow-list, return `400` `{ "error": "Invalid or expired sign-in link" }`.
5. Perform best-effort `user_settings` verified-email seeding using the resolved `normalized_email`.
6. Sign and return the user JWT (`200`).

Why `POST` only:
- Email security scanners frequently pre-fetch links via `GET`. Because the email points to the Angular `/login/verify?token=...` route and token redemption requires a JavaScript `POST` to `/api/auth/otp/verify-link`, plain `GET` prefetchers do not consume the single-use token.
- Because the token resolves the challenge without requiring client-side email state, magic links work seamlessly across tabs and devices.

Errors:
- `400` `{ "error": "Invalid or expired sign-in link" }`.
- `500` `{ "error": "Token error" }` if JWT signing fails.
- `503` `{ "error": "Authentication service temporarily unavailable" }` if Redis is unavailable.

---

### `POST /api/login` (optional email/password fallback)

Fallback password login for development and emergencies when email delivery is unavailable.

Request:
```json
{ "email": "owner@example.com", "password": "string" }
```

Success response (`200`):
```json
{ "token": "<jwt>" }
```

Rules:
- If `AUTH_USERS_JSON` is unset, empty, or `{}`: return `403` `{ "error": "Password login is disabled" }`.
- Password attempts are protected per normalized account (5 failures, 1-minute base lockout doubling up to 1 hour) and per client IP (10 failures, same backoff). Locked requests return `429` with `Retry-After` and `{ "error": "Too many attempts. Try again later.", "retry_after_seconds": <n> }` before password comparison. Unknown emails follow the same failure/lockout behavior.
- A successful login resets account failures and releases its own per-IP in-flight attempt without clearing prior IP failures. If the Redis guard is unavailable, authentication fails open: normal credential checks and JWT issuance continue. Wrong credentials still return `401`.
- If `AUTH_USERS_JSON` is invalid JSON: return `500` `{ "error": "Configuration error" }`.
- Validate JSON and normalize/validate `email`; return `400` (`{ "error": "Invalid request" }` or `{ "error": "Invalid email address" }`) on failure.
- Look up the normalized email in the normalized `AUTH_USERS_JSON` map and compare passwords in constant time (`subtle.ConstantTimeCompare`). Unknown email and wrong password both return `401` `{ "error": "Unauthorized" }`.
- Derive `sub = hex(SHA-256(normalized_email)[:16])`, sign user JWT (`sub`, `exp = now + 24h`), and return `200`.
- Password login does **not** auto-seed `user_settings`, because it does not prove mailbox ownership.

---

### `POST /api/admin/login` (admin)

Request:
```json
{ "password": "string" }
```

Success response (`200`):
```json
{ "token": "<admin-jwt>" }
```

Validation failures:
- `400` with `{ "error": "Invalid request" }` when body cannot be parsed.
- `401` with `{ "error": "Unauthorized" }` when password is missing or wrong.
- `500` with `{ "error": "Token error" }` if signing fails.
- `503` with `{ "error": "Configuration error" }` when `ADMIN_JWT_SECRET` is empty.
- Admin attempts are rate-limited per client IP (5 failures) and globally (20 failures) with exponential lockouts from 1 minute up to 1 hour. Locked requests return `429` with `Retry-After` and `retry_after_seconds`. A successful login releases its own in-flight attempt but does not erase global failure history. The guard fails open when Redis is unavailable; missing `ADMIN_PASSWORD` and wrong passwords still return `401`.
- Password comparisons use constant-time comparison of fixed-length SHA-256 digests.

---

## Redis Login OTP State

Key prefix: `coverletter:auth-otp:` (distinct from `coverletter:email-verification:` used by `domains/settings`).

Keys:
- `challenge:<email_digest>` — hash with `challenge_id`, `sub`, `code_mac`, `link_token_digest`, `attempts`; TTL 10 minutes.
- `link:<link_token_digest>` — string `<email_digest>:<challenge_id>`; TTL 10 minutes.
- `cooldown:<email_digest>` — string `challenge_id` (or sentinel for non-allow-listed requests); TTL 60 seconds.
- `sends:<email_digest>` — hourly send counter; TTL 1 hour from the first send reservation.

Limits:
- 6-digit numeric code, uniformly generated with `crypto/rand` and zero-padded;
- 32-byte random magic-link token generated with `crypto/rand`, encoded as raw base64url;
- challenge & link lifetime: 10 minutes;
- resend cooldown: 60 seconds;
- maximum 6-digit code attempts per challenge: 5;
- maximum sends per email per fixed hour: 5.

Security properties:
- Redis stores no plaintext OTP code, no raw magic-link token, and no raw email address.
- `key = HMAC-SHA256(JWT_SECRET, "coverletter-auth-login-otp-v1")` (domain-separated from `domains/settings`). Rotating `JWT_SECRET` invalidates outstanding login challenges.
- `email_digest = HMAC-SHA256(key, "email", normalized_email)`.
- `link_token_digest = HMAC-SHA256(key, "link", raw_token)`.
- `code_mac = HMAC-SHA256(key, "code", sub, challenge_id, code)`.
- Constant-time MAC comparison is used for code verification.
- Codes, raw link tokens, MACs, and raw email addresses are never logged.
- Redis Lua scripts perform send admission/replacement (including cleaning up the superseded `link:<old_digest>`), rollback, code attempt reservation, code compare-and-delete, and atomic magic-link redemption across API replicas.
- Reserving a code attempt happens before comparison: a correct code on the 5th attempt succeeds; an incorrect 5th attempt exhausts and deletes the challenge, its link reverse-index, and cooldown so the user can request a new email immediately.

---

## Outbound Login Email

Login OTP emails use the shared generic `otp` envelope on `EMAILS_TO_SEND_QUEUE` (default `emails_to_send`) via the shared capped email queue (`EMAIL_QUEUE_MAX_DEPTH`, default `500`; queue-full rolls back the challenge and returns `503`), consumed by `cmd/emailer`.

Producer envelope fields:
- `id`: `auth-login-otp-<challenge_id>`;
- `type`: `otp`;
- `to`: normalized allow-listed email;
- `subject`: server-owned sign-in subject (e.g. `"Your sign-in link for The Curator"`);
- `html` and `text`: server-owned bodies containing:
  - a prominent sign-in link/button pointing to `${APP_BASE_URL}/login/verify?token=<raw_token>`;
  - the 6-digit fallback code with brief guidance to use it on the login page if preferred;
  - the 10-minute expiry notice and an ignore-if-unrequested safety note.

Delivery is asynchronous and at-least-once; the API returns `202` after enqueue and exposes no delivery receipt.

---

## Post-Login `user_settings` Seeding (OTP Login Only)

After successful OTP verification (`POST /api/auth/otp/verify` or `POST /api/auth/otp/verify-link`):
- Target `cover_letter_<sub>.user_settings`, document `_id: "default"`.
- Conditionally seed the document **only** if no document exists yet or the existing document has `email == ""`:
  - `email`: normalized login email;
  - `email_verified`: `true`;
  - `email_verified_at`: current UTC timestamp;
  - `updated_at`: current UTC timestamp;
  - `created_at`: current UTC timestamp (set on insert, preserved if document already existed with empty email).
- If a non-empty `email` is already stored in `user_settings`, leave the document completely untouched (preserving any custom notification address or verification state).
- **Best-effort failure handling**: if the MongoDB read/write fails, log the error and still issue the JWT (`200`) so transient DB errors do not lock the user out of logging in.

---

## Edge Rate Limiting and Middleware

- Protected user routes validate the user JWT with `JWT_SECRET` and extract `sub` into Gin context for per-user DB derivation.
- Protected admin routes under `/api/admin/*` require `role == "admin"` and validate the token with `ADMIN_JWT_SECRET`.
- In production (Traefik), edge rate limiting applies to `POST /api/login`, `POST /api/admin/login`, `POST /api/auth/otp/request`, `POST /api/auth/otp/verify`, and `POST /api/auth/otp/verify-link`, alongside the general API rate-limit, in-flight, and request-buffering guardrails. `GET /api/auth/config` is excluded from strict login throttling so initial `/login` page loads are not rate-limited.
- The shared API rate-limit middleware adds per-IP auth-tier fixed-window limits in addition to existing auth lockouts/OTP IP windows; all guards preserve their existing 429/Retry-After and fail-open-on-Redis behavior.
- OTP endpoints also enforce per-client-IP Redis fixed-window limits before touching OTP state: request 10/hour/IP, code verification 20/15 minutes/IP, and magic-link verification 20/15 minutes/IP. Denied requests return `429` with `Retry-After` and `retry_after_seconds`, and create no per-email OTP keys. This guard fails open on Redis errors; the OTP store itself still returns `503` if Redis is unavailable.
- Auth-guard Redis keys live under `coverletter:auth-guard:` and are HMAC-SHA256 digests of kind, scope, and identifier; raw emails and IPs are not stored in key names. Password-attempt hashes carry bounded 24-hour TTLs; window counters expire with their window. Redis Lua scripts make reservation, completion, and window admission atomic across API replicas.
- User JWT middleware requires HS256, a valid non-empty `sub`, and a valid `exp`. Admin middleware additionally requires `role == "admin"` and rejects valid non-admin roles with `403`. Missing required claims or disallowed algorithms return `401`; an empty signing secret returns `503`.
- Startup validates secrets before listening. Production (the default when `APP_ENV` is absent or not dev/test) refuses to start if either secret is empty, shorter than 32 bytes, the placeholder, or identical to the other secret.

---

## Implementation and Wiring

- Canonical implementations live in `domains/auth/` (`login.go`, `admin_login.go`, `otp.go`, `otp_store.go`, `config.go`, or equivalent cohesive files) and are re-exported through `facade/`.
- `main.go` loads and validates runtime secrets, configures trusted proxies, creates the Redis auth guard, and wires the Redis OTP store, Redis email queue, and guards into auth handlers via `facade/`.
- Guard primitives live in `attempt_guard.go`; secret validation lives in `runtime_config.go`; client-IP configuration lives in `../../middleware/clientip.go`.
