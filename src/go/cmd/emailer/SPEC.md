# SMTP Emailer Specification

**This file is the authoritative reference for the Go SMTP email worker.**
Agents editing files in `src/go/cmd/emailer/` MUST consult this file before making changes.

It exists to prevent contract drift between email producers (API, authentication, job notifications), the Redis email queue, and SMTP delivery.

> Shared references: `../../../spec.md`, `../api/SPEC.md`

---

## 1. Purpose and Scope

The `emailer` service is a long-lived Go worker that consumes outgoing email envelopes from a single Redis queue and delivers each one through an SMTP server using STARTTLS or implicit TLS (SMTPS).

The worker is **transport-only**. Producers are responsible for all content: subject, HTML body, optional plain-text body, templates, signatures, and the recipient address. The worker does not render templates, convert Markdown, resolve identities, or read MongoDB.

This document covers:
- runtime behavior and SMTP session rules of the Go emailer worker;
- the generic email envelope and Redis queue contract;
- consumption, retry, and recovery semantics;
- environment variables and Swarm secret wiring;
- validation, logging, and shutdown behavior.

This document does **not** define:
- email templates, subject wording, or body rendering;
- OTP generation, storage, expiration, or login flow;
- new-job detection, ranking, digests, or notification recipient selection;
- delivery status persistence or delivery receipts;
- HTTP routes, frontend behavior, or authentication;
- multiple recipients, cc/bcc, or dead-letter storage.

---

## 2. Runtime and Entry Point

| Item | Value |
|---|---|
| Language | Go |
| Service folder | `src/go/cmd/emailer` |
| Library | Go standard library `net/smtp` only (no third-party mail package) |
| Authentication | `smtp.PlainAuth` |
| Transport security | Mandatory TLS via STARTTLS (explicit upgrade) or implicit TLS/SMTPS on port 465 |
| Queue | Redis list, single FIFO queue |
| Concurrency | Fixed 1 (one message at a time) |
| Database | None |

The worker runs as a long-lived process with a single sequential consumer. It uses the Go standard library `net/smtp` with `crypto/tls` for the TLS configuration and `strings`/MIME helpers for header and message assembly.

High-level flow:
1. Atomically claim the next envelope from the Redis email queue into a processing list.
2. Validate the envelope. Invalid messages are acknowledged and logged without SMTP delivery.
3. Open a new SMTP connection, require TLS (STARTTLS or implicit TLS), authenticate, and send the message.
4. On success, acknowledge the message by removing it from the processing list.
5. On failure, retry up to 3 total attempts, then drop and log.
6. Repeat until shutdown is requested.

## 2.1 Observability

The emailer exposes the internal `/metrics` server (`METRICS_ADDR`, default `:9090`) with `/healthz` and `/readyz` (Redis connectivity). It exports queue depth for the source and processing list, sent/failed/rejected/retry counters by email type, SMTP delivery duration, and `coverletter_emailer_last_success_timestamp_seconds`. Logs remain structured JSON and must not include message bodies or full recipient addresses. See `docs/observability/SPEC.md`.

---

## 3. Redis Queue Contract

### 3.1 Queue

| Item | Value |
|---|---|
| Queue name env var | `EMAILS_TO_SEND_QUEUE` |
| Default queue name | `emails_to_send` |
| Processing list | `<queue>:processing` (for example `emails_to_send:processing`) |
| Producer direction | Atomic capped `RPUSH` (enqueue at the right/tail only while `LLEN < EMAIL_QUEUE_MAX_DEPTH`) |
| Consumer claim | Atomic move from the left of `<queue>` to `<queue>:processing`, wrapped with a claim timestamp |
| Ordering | FIFO by enqueue order |

All email kinds share this single queue. There are no separate OTP or notification queues and no priority lanes. A slow or failing message can delay later messages, including OTP emails.

The worker does not use per-user MongoDB databases. Payloads are not required to include `user_id`; producers must not rely on the emailer for per-user DB scoping.

### 3.2 Generic envelope

Every queue item is a JSON object:

```json
{
	"id": "optional-producer-message-id",
	"type": "otp",
	"to": "recipient@example.com",
	"subject": "Email subject",
	"html": "<p>HTML body</p>",
	"text": "Optional plain-text body",
	"reply_to": "reply@example.com"
}
```

| Field | Type | Required | Rules |
|---|---|---|---|
| `id` | string | No | Producer-generated correlation identifier used only for logging; the emailer does not deduplicate by `id` |
| `type` | string | Yes | One of `otp`, `job_notification` |
| `to` | string | Yes | Exactly one recipient email address; no arrays, cc, or bcc |
| `subject` | string | Yes | Non-empty; must not contain CR or LF |
| `html` | string | Yes | Non-empty HTML body |
| `text` | string | No | Non-empty plain-text alternative when present |
| `reply_to` | string | No | Single valid email address when present; must not contain CR or LF |

Rules:
- `type` is used for validation and logging only. The emailer does not apply type-specific rendering or expiration behavior.
- Unknown/extra JSON fields are ignored.
- Missing or invalid required fields, an unknown `type`, a non-string field value, or a header value containing CR/LF makes the envelope invalid.
- Invalid envelopes are acknowledged (removed from the processing list) and logged as rejected; they are never retried and never sent.
- The emailer does not enforce OTP expiration or TTL. Producers must ensure an OTP is only queued while it should still be deliverable.

### 3.3 Payload examples

Current `otp` producers are the auth domain for email OTP/magic-link login (`POST /api/auth/otp/request`) and the settings domain for saved-email verification (`POST /api/settings/email/verification-code`). The `job_notification` producer is the `alerter` worker (`../alerter/SPEC.md`). A `cover_letter` type is not supported.

OTP email (illustrative example):

```json
{
	"id": "3f0c6d1e-otp",
	"type": "otp",
	"to": "jane@example.com",
	"subject": "Your login code",
	"html": "<p>Your login code is <strong>123456</strong>.</p>"
}
```

New-job notification (producer defined outside this specification):

```json
{
	"id": "3f0c6d1e-job-notification",
	"type": "job_notification",
	"to": "jane@example.com",
	"subject": "New matching jobs",
	"html": "<p>3 new jobs matched your preferences.</p>"
}
```

### 3.4 At-least-once consumption

- Claiming a message moves it from the main queue into `<queue>:processing`.
- On successful delivery, the exact claimed entry is removed from the processing list.
- On rejection (invalid envelope) or exhaustion of retries, the entry is also removed from the processing list and logged.
- If the worker crashes after SMTP accepted the message but before removal from the processing list, the message is redelivered. Delivery is therefore **at-least-once**, and duplicate emails are possible. There is no deduplication store.
- At startup, all entries in `<queue>:processing` are claimed as orphaned and returned to the tail (enqueue end) of the main queue for redelivery. Orphan requeue uses the same atomic depth cap and leaves entries in processing when the main queue is full rather than exceeding the cap or dropping messages.
- While running, the worker periodically checks the processing list and returns entries older than 2 minutes to the tail of the main queue. Processing entries wrap the envelope with a claim timestamp:

```json
{
	"claimed_at": "2026-12-28T10:00:00Z",
	"payload": { "type": "otp", "to": "...", "subject": "...", "html": "..." }
}
```

The wrapper exists only in the processing list; the main queue contains bare envelopes.

### 3.5 Retry policy

- Each claimed message gets up to **3 total delivery attempts** (initial attempt plus 2 retries).
- Retries happen inline while the entry remains in the processing list, with delays of **1 second** after the first failure and **5 seconds** after the second failure.
- Every delivery failure is retried, without distinguishing transient 4xx from permanent 5xx SMTP statuses. This includes connection failures, timeouts, TLS/STARTTLS failures, authentication failures, and MAIL/RCPT/DATA errors.
- After the third failed attempt, the message is dropped: removed from the processing list and logged as failed. There is no dead-letter list.
- Invalid envelopes are not retried (see 3.2).

---

## 4. SMTP Session Contract

### 4.1 Connection and TLS

Each email uses a fresh SMTP connection; connections are not reused across messages.

The TLS mode is selected by `SMTP_TLS_MODE` (`starttls` or `implicit`). When unset, port 465 uses `implicit` and every other port uses `starttls`.

Required sequence for both modes:

1. Dial the SMTP host/port over plain TCP.
2. Establish TLS with a `tls.Config` whose only explicit setting is `ServerName` set to the SMTP host:
   - `starttls`: create the SMTP client, then `StartTLS` (explicit upgrade);
   - `implicit`: wrap the connection with `tls.Client` and complete the handshake before creating the SMTP client; do not issue `STARTTLS`.
3. Normal certificate verification remains enabled. `InsecureSkipVerify` must never be set, and no custom CA or explicit `MinVersion` is configured, so the Go default TLS version floor and system roots apply.
4. `Auth` with `smtp.PlainAuth` using the configured username and password.
5. `Mail` from `SMTP_FROM`.
6. `Rcpt` for the single `to` address.
7. `Data`, write the message, close the data writer.
8. `Quit`.

Rules:
- TLS is mandatory. Credentials are sent only after a successful TLS handshake (STARTTLS upgrade or implicit TLS).
- If the server does not offer STARTTLS or the TLS handshake fails, the worker must never fall back to plaintext and must never call `Auth`.
- TLS/STARTTLS failure is treated as a delivery failure and follows the retry policy.
- No startup SMTP probe is performed; the worker does not fail startup solely because the SMTP server is unreachable. Configuration/secrets are still validated fail-fast.

### 4.2 Timeouts

`net/smtp` has no built-in timeouts. The worker applies:
- a dial timeout via `SMTP_DIAL_TIMEOUT` (default `10s`);
- a per-message session deadline via `SMTP_MESSAGE_TIMEOUT` (default `30s`) covering the connection, TLS/STARTTLS, authentication, envelope commands, and DATA transfer.

Both values are Go duration strings and must be positive.

### 4.3 Message construction

- Envelope sender is `SMTP_FROM`. Exactly one `RCPT TO` is issued for `to`.
- The `From` header uses `SMTP_FROM_NAME` and `SMTP_FROM` when a display name is configured; otherwise it uses `SMTP_FROM`.
- `Reply-To` is included only when `reply_to` is present.
- `Subject` is UTF-8 encoded using standard MIME header encoding.
- CR and LF are rejected in all header values (`to`, `subject`, `reply_to`, and configured sender/display name) to prevent header injection.
- When `text` is absent, the body is sent as HTML-only (`text/html; charset=UTF-8`).
- When `text` is present, the body is sent as `multipart/alternative` with a `text/plain; charset=UTF-8` part and a `text/html; charset=UTF-8` part.
- The worker does not add signatures, footers, tracking, or modify the HTML/text content.

---

## 5. Environment Variables and Secrets

### 5.1 Environment

| Variable | Default | Required | Used for |
|---|---|---|---|
| `REDIS_HOST` | `localhost` | No | Redis host (dev/local) |
| `REDIS_PORT` | `6379` | No | Redis port (dev/local) |
| `REDIS_SENTINELS` | none | No | Comma-separated Redis Sentinel endpoints (`host:port,...`); takes precedence over `REDIS_HOST`/`REDIS_PORT` in production |
| `REDIS_MASTER_NAME` | `coverletter-redis` | No | Redis Sentinel master name |
| `EMAILS_TO_SEND_QUEUE` | `emails_to_send` | No | Main Redis email queue name |
| `EMAIL_QUEUE_MAX_DEPTH` | `500` | No | Shared main-queue depth cap (`LLEN` before producer enqueue or orphan requeue) |
| `EMAIL_SEND_BUDGET_PER_HOUR` | `100` | No | Global UTC-hour SMTP delivery attempt budget (positive integer) |
| `EMAIL_SEND_BUDGET_PER_DAY` | `500` | No | Global UTC-day SMTP delivery attempt budget (positive integer) |
| `SMTP_HOST` | none | Yes | SMTP server hostname (also used as TLS `ServerName`) |
| `SMTP_PORT` | `25` | No | SMTP port; integer `1..65535` |
| `SMTP_FROM` | none | Yes | Envelope sender and default `From` address |
| `SMTP_FROM_NAME` | none | No | Optional display name for the `From` header |
| `SMTP_USERNAME` | none | Yes | SMTP authentication username |
| `SMTP_PASSWORD` | none | Yes | SMTP authentication password |
| `SMTP_TLS_MODE` | auto | No | `starttls` or `implicit`; when unset, port 465 selects `implicit`, other ports select `starttls` |
| `SMTP_DIAL_TIMEOUT` | `10s` | No | TCP dial timeout (Go duration) |
| `SMTP_MESSAGE_TIMEOUT` | `30s` | No | Per-message SMTP session deadline (Go duration) |

### 5.2 Swarm secrets

In production, credentials are stored as Docker Swarm secrets and exported into the process environment by the container entrypoint, matching the repository's existing secret pattern:

- `COVERLETTER_SMTP_USERNAME` → exported as `SMTP_USERNAME`
- `COVERLETTER_SMTP_PASSWORD` → exported as `SMTP_PASSWORD`

Example entrypoint pattern:

```sh
export SMTP_USERNAME="$$(cat /run/secrets/COVERLETTER_SMTP_USERNAME)" && \
export SMTP_PASSWORD="$$(cat /run/secrets/COVERLETTER_SMTP_PASSWORD)" && \
exec ./emailer
```

Host, port, sender, and timeouts are non-secret environment configuration.

### 5.3 Startup validation

The worker fails fast (exits non-zero) when:
- `SMTP_HOST`, `SMTP_FROM`, `SMTP_USERNAME`, or `SMTP_PASSWORD` is missing or empty;
- `SMTP_PORT` is not an integer in `1..65535`;
- `SMTP_TLS_MODE`, when set, is not `starttls` or `implicit`;
- `SMTP_DIAL_TIMEOUT` or `SMTP_MESSAGE_TIMEOUT`, when set, fails to parse as a Go duration or is non-positive;
- `EMAIL_SEND_BUDGET_PER_HOUR` or `EMAIL_SEND_BUDGET_PER_DAY` is not a positive integer;
- `SMTP_FROM`/`SMTP_FROM_NAME` contain CR or LF.

Redis connectivity and SMTP reachability are not required for startup validation; connection failures are handled during consumption/delivery.

---

## 6. Logging, Shutdown, and Failure Behavior

### 5.4 Outbound send budget and breaker behavior

The emailer enforces a global Redis-backed outbound SMTP attempt budget using fixed UTC-hour and UTC-day windows:

- keys: `coverletter:emailer:budget:hour:<YYYYMMDDHH>` and `coverletter:emailer:budget:day:<YYYYMMDD>`, with TTLs to the next window boundary;
- every actual SMTP delivery attempt (including retries) atomically reserves one unit against both ceilings;
- the worker checks the budget before claiming a queue entry and pauses with bounded backoff when exhausted;
- if a reservation is denied after a claim race, the claim is requeued to the main queue without an SMTP call;
- Redis budget errors fail closed and pause/requeue rather than allowing unbounded sends.

### 6.1 Logging

The worker emits structured logs per message event with:
- timestamp and level;
- `id` when present in the envelope;
- `type`;
- recipient masked so the local part is not recoverable (for example `j***@example.com`);
- attempt number and maximum attempts;
- outcome (`sent`, `rejected`, `retrying`, `failed`);
- SMTP status/error summary when available.

The worker must never log:
- `SMTP_PASSWORD` or any authentication secret;
- the email HTML/text body;
- OTP codes (including any OTP present in the body);
- full recipient local parts or full raw envelopes.

### 6.2 Graceful shutdown

On SIGTERM/SIGINT:
1. Stop claiming new messages from the queue.
2. Allow the in-flight delivery attempt to finish, bounded by the remaining `SMTP_MESSAGE_TIMEOUT` deadline.
3. If the in-flight attempt succeeds, acknowledge it by removing it from the processing list.
4. If the in-flight attempt fails and retries remain, do not start further retries during shutdown; leave the entry in the processing list so startup recovery requeues it.
5. Exit.

### 6.3 Failure summary

| Condition | Behavior |
|---|---|
| Malformed JSON / invalid envelope / unknown type | Remove from processing list, log `rejected`, no SMTP |
| SMTP/network/timeout/TLS/Auth/5xx failure | Retry inline per 3.5, up to 3 total attempts |
| Attempts exhausted | Remove from processing list, log `failed`, no dead-letter |
| Worker crash mid-delivery | Processing entry recovered on startup/2-minute sweep and redelivered |
| SMTP server does not offer STARTTLS | Fail delivery, retry per 3.5, never fall back to plaintext |
| Redis unavailable | Worker reconnects with backoff; no messages are lost or acknowledged while disconnected |

---

## 7. Relationship to Other Specifications

- **Producers** must enqueue the generic envelope described in section 3.2. They own rendering and recipient selection.
- **Settings email verification** enqueues an `otp` envelope after generating and storing the code; ownership verification, its limits, and Redis challenge state are owned by `../api/domains/settings/SPEC.md`.
- **Authentication** login OTP/magic-link flow enqueues an `otp` envelope; allow-list enforcement, challenge generation, verification, and JWT issuance are owned by `../api/domains/auth/SPEC.md`.
- **New-job notifications** are rendered by the `alerter` worker and enqueued as `job_notification` envelopes; job selection, digesting, and recipient rules are owned by `../alerter/SPEC.md`.
- **Deployment** (Swarm service definition, Dockerfile, secret creation) is handled outside this specification. This file defines the worker contract, environment, and secret names.
