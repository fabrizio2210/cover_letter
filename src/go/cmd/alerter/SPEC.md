# Job Alert Alerter Specification

This file is the authoritative contract for the Go job-alert evaluator worker.

> Shared references: `../../../spec.md`, `../api/domains/alerts/SPEC.md`, `../emailer/SPEC.md`

## Runtime

| Item | Value |
|---|---|
| Language | Go |
| Service folder | `src/go/cmd/alerter` |
| Entry point | `main.go` |
| Modes | long-lived poll loop; `--once` for deterministic evaluation |
| Replicas | 1 |
| Database | MongoDB global job data plus per-user `cover_letter_<sub>` databases |
| Queue | Redis email list and enrichment retirement-check list |

On each tick the worker:

1. Enumerates user databases matching `^cover_letter_`, excluding `cover_letter_global` and the configured global database.
2. Loads global `job-descriptions` with company lookup once per tick.
3. Loads due enabled alerts (`enabled: true`, `next_run_at <= now`) per user database.
4. Loads user scores and settings once per database with due alerts.
5. Evaluates each due alert, renders/enqueues digests when changed, and saves state only after queue success.
6. Optionally enqueues retirement-check messages for open tracked jobs.

Redis and per-database errors are logged. A `--once` run returns a non-zero exit code when a tick reports an error. Long-lived mode continues polling after errors. SIGINT/SIGTERM triggers graceful shutdown.

## Observability

The alerter exposes `/metrics`, `/healthz`, and `/readyz` (Mongo/Redis) on `METRICS_ADDR` (default `:9090`). It exports tick outcome/duration counters, alerts evaluated, digests enqueued, retirement checks enqueued, last-success timestamp, and email/retirement queue depths. See `docs/observability/SPEC.md`.

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `MONGO_HOST` | required | MongoDB URI |
| `REDIS_HOST` / `REDIS_PORT` | `localhost` / `6379` | Standalone Redis |
| `REDIS_SENTINELS` / `REDIS_MASTER_NAME` | none | Sentinel failover mode when sentinels are set; master required |
| `EMAILS_TO_SEND_QUEUE` | `emails_to_send` | Digest producer queue |
| `EMAIL_QUEUE_MAX_DEPTH` | `500` | Shared email queue admission cap; digest enqueue failure leaves alert state unchanged for retry |
| `CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME` | `enrichment_retiring_jobs_queue` | Retirement-check producer queue |
| `APP_BASE_URL` | required | Absolute http(s) base URL for filtered Job Discovery links |
| `ALERT_POLL_INTERVAL` | `5m` | Positive Go duration |
| `ALERT_DIGEST_HOUR_UTC` | `8` | 0–23 |
| `ALERT_WEEKLY_DAY_UTC` | `1` | 0–6, Go weekday numbering (Monday=1) |
| `ALERT_MAX_EMAIL_ITEMS` | `25` | Maximum items displayed across a digest; totals remain accurate and overflow is noted |
| `ALERT_MAX_TRACKED_JOBS` | `500` | Positive cap on stored snapshot jobs and retirement-check fan-out per alert evaluation |
| `MAX_PREFERENCES_PER_IDENTITY` | `20` | Upper bound used when validating stored filters with jobfilter (invalid/non-positive falls back to `20`) |
| `RETIREMENT_CHECK_COOLDOWN_SECONDS` | `3600` | Per-job retirement-check Redis dedup/cooldown TTL used by the publisher |
| `ALERT_ENQUEUE_RETIREMENT_CHECKS` | `1` | `1`/`true` enables retirement-check enqueueing, `0`/`false` disables |

## Scheduling

Alerts use UTC scheduling through `internal/alerttime`. Daily alerts run at `ALERT_DIGEST_HOUR_UTC`; weekly alerts run on `ALERT_WEEKLY_DAY_UTC` at that hour. `NextRun` always returns the next scheduled instant strictly after now. After an evaluation, `next_run_at` advances to the next schedule after the evaluation time.

## Evaluation and diff semantics

Alerts are evaluated with the shared `internal/jobfilter` package, using the same matching, score selection, and preference-count rules as `GET /api/job-descriptions`. The alerter always scans global job descriptions and never uses the top-job materialized list.

Given the previous snapshot and current matches:

- **New jobs**: currently matched open jobs (`is_open != false`) whose `job_id` was not in the previous snapshot.
- **Retired jobs**: previously tracked open jobs that are now closed (`is_open == false`) or missing/deleted from global `job-descriptions`.
- **Filter fallout**: previously tracked open jobs that still exist and remain open but no longer match the filter are dropped from the snapshot without being reported as retired.
- **No duplicates**: the next snapshot contains current matches, so a retirement is reported at most once.
- Closed jobs are included in the next snapshot when `hide_closed` is false and excluded when it is true, without changing retirement reporting.
- Current matches are sorted by weighted score descending (job ID ascending on ties) and capped at `ALERT_MAX_TRACKED_JOBS` (default `500`). New jobs are derived only from the capped current set; jobs falling outside the cap are dropped like filter fallout and are not reported as retired. Retirement checks are emitted only for capped current jobs.

If the user has no saved verified email, the alert is skipped without changing its snapshot, `last_checked_at`, or `next_run_at`, and without enqueueing retirement checks, so changes are preserved and picked up when verification returns. Email for the user must be non-empty and `email_verified == true`.

Stored filters are validated with `internal/jobfilter` before evaluation. If a legacy stored filter fails current validation (`search > 200` characters, non-finite or out-of-range `score_threshold`, or `min_preferences_met` outside `[0, MAX_PREFERENCES_PER_IDENTITY]`), the worker logs a warning and advances `next_run_at` without changing the snapshot so the alert does not stay permanently due.

## Digest delivery

When new or retired jobs exist, the worker renders an HTML digest with `html/template` and a plain-text alternative. Content is escaped automatically; job links are restricted to `http`/`https`. The digest includes New Jobs and Retired Jobs sections, accurate totals, overflow notices, and a link to the filtered `/dashboard/job-discovery` URL using the saved alert filter.

The worker enqueues a generic email envelope to `EMAILS_TO_SEND_QUEUE` with:

- `type: "job_notification"`
- `to`: the verified user email
- `subject`: counts of new and retired jobs
- `html` and `text`: rendered digest bodies
- `id`: alert id plus evaluation timestamp

When there are no changes, no email is sent, but the snapshot and scheduling fields are still updated.

**Retry-safe ordering**: the worker updates snapshot, `last_checked_at`, `last_notified_at`, `tracked_job_count`, and `next_run_at` only after Redis `RPUSH` succeeds. A failed enqueue leaves all state unchanged so the due alert retries on a later tick. As with any at-least-once queue, a crash after enqueue but before state persistence can produce a duplicate digest; at-most-once delivery is not guaranteed.

## Retirement checks

When enabled, the worker collects open tracked jobs from evaluated alerts (never from unverified alerts, whose delivery is skipped) and enqueues `JobRetireEvent` proto-JSON messages to `CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME`. Messages use `UseProtoNames` JSON, include `user_id`, `job_id`, `identity_id`, `workflow_id: "job_alerts"`, and `emitted_at`, and are deduplicated by `job_id` within a tick across all databases and alerts. Publishing failures are logged and do not roll back digest state.

## Tests

- `config_test.go`: defaults, overrides, validation.
- `diff_test.go`: new/retired/delete/filter-fallout/hide_closed/no-double-retirement semantics and tracked-job cap behavior.
- `digest_test.go`: escaping, safe URLs, filter link encoding, item cap and overflow.
- `worker_test.go`: queue-first state updates, queue failure, no-change ticks, unverified skipping without retirement checks, invalid stored-filter advancement, retirement-check deduplication, and retired digest delivery.
