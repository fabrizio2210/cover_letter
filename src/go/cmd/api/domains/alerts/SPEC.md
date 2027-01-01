# Job Alerts Domain Specification

This file owns the backend REST contract for job alerts.

> Shared contracts: `../../SPEC.md`, `../../../internal/proto/common/common.proto`

## Scope

- `src/go/cmd/api/domains/alerts/`
- Routes registered under `/api/job-alerts`
- Per-user collections `job_alerts` and `job_alert_snapshots`
- Cleanup hook invoked by `domains/identities.DeleteIdentity`

## Models

`common.proto` defines `JobAlertFilter`, `JobAlert`, `JobAlertTrackedJob`, `JobAlertSnapshot`, `CreateJobAlertRequest`, and `UpdateJobAlertRequest`.

- `JobAlertFilter` mirrors `GET /api/job-descriptions` filters: `identity_id`, `company_id`, `search`, `score_threshold`, `min_preferences_met`, `remote_only`, and `hide_closed`.
- `cadence` is either `daily` or `weekly`.
- `JobAlert.enabled` defaults to `true` on creation.
- `UpdateJobAlertRequest` uses presence-aware optional fields so a partial update cannot overwrite omitted values.
- Response timestamps are protobuf timestamps serialized in the shared API timestamp format.

## Storage

All alert data is scoped by the authenticated JWT `sub` in database `cover_letter_<sub>`:

- `job_alerts`: one lean alert document per alert.
  - Index `{ enabled: 1, next_run_at: 1 }` for worker due queries.
  - Index `{ "filter.identity_id": 1 }` for identity cleanup.
- `job_alert_snapshots`: one snapshot document per `alert_id`.
  - Unique index on `alert_id`.
  - Stores tracked job metadata so retired/deleted jobs can still be rendered in digests.
  - Snapshot payloads are omitted from list responses.

`tracked_job_count` on the alert mirrors the current snapshot size and is updated whenever a snapshot is seeded, reset, or evaluated. Snapshot contents are sorted by weighted score descending (job ID ascending on ties) and capped at `ALERT_MAX_TRACKED_JOBS` (default `500`) top matches so broad filters cannot bloat MongoDB documents or trigger unbounded retirement checks.

## Endpoints

All endpoints require a valid user JWT and derive the database from its `sub` claim.

### `GET /api/job-alerts`

Lists alerts for the authenticated user ordered by `created_at` descending. Returns metadata and `tracked_job_count` without full snapshots.

### `POST /api/job-alerts`

- Validates a non-empty name, cadence, required filter object, and filter fields using the same rules as Job Discovery (`identity_id`/`company_id` ObjectID format, `search <= 200` characters, finite `score_threshold` in `[0, 5]`, and `min_preferences_met` in `[0, MAX_PREFERENCES_PER_IDENTITY]`).
- Returns `409 Conflict` when the user has no saved email with `email_verified == true`.
- Returns `409 Conflict` when the user already has 20 alerts. Count and insert are serialized per user with an in-process lock to prevent concurrent creates from exceeding the cap.
- Returns `429 Too Many Requests` with `Retry-After` and `retry_after_seconds` when the per-user snapshot-scan rate limit is exceeded (`ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE` default `10`, `ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY` default `100`). Rate-limit checks fail open on Redis errors.
- Evaluates the filter immediately against global job descriptions and the user's scores, then stores the alert and initial snapshot.
- Computes `next_run_at` from the alert cadence, `ALERT_DIGEST_HOUR_UTC` (default `8`), and `ALERT_WEEKLY_DAY_UTC` (default `1`, Monday) in UTC.
- Returns `201 Created` with the alert.

### `PUT /api/job-alerts/:id`

- Supports partial updates to `name`, `cadence`, `enabled`, and/or `filter`.
- A `false -> true` enable transition re-checks verified email and returns `409 Conflict` if unverified.
- Enabling recomputes `next_run_at`.
- Changing cadence recomputes `next_run_at`.
- Changing any normalized filter field replaces the snapshot immediately, recomputes `tracked_job_count`, and uses the new matches as the baseline. Filter-changing updates consume the same per-user snapshot-scan budget as creates and return `429` with `Retry-After` before any mutation when limited; Redis errors fail open.
- Name-only, cadence-only, enabled-only, or unchanged-filter updates never reset the snapshot and bypass the snapshot-scan rate limit.
- Returns `404` when the alert does not exist in the caller's database.

### `DELETE /api/job-alerts/:id`

Deletes the alert and its snapshot. Returns `404` when the alert does not exist.

## Identity deletion hook

Deleting an identity removes all alerts whose `filter.identity_id` matches that identity and their snapshots. Cleanup is best-effort and logged, consistent with the existing top-job-list cleanup; `main.go` wires `identities.SetAlertCleanup` to `alerts.RemoveAlertsForIdentity`.

## Filter parity and seeding

Snapshot seeding loads all global `job-descriptions` with company lookup and the user's `job-preference-scores`, then applies `internal/jobfilter` with the same matching and best-score selection rules as Job Discovery. It intentionally does not use the top-100 materialized Job Discovery fast path.

## Configuration

| Variable | Default | Used by |
|---|---|---|
| `ALERT_DIGEST_HOUR_UTC` | `8` | `next_run_at` calculation |
| `ALERT_WEEKLY_DAY_UTC` | `1` | Weekly `next_run_at` calculation (Go weekday, Monday=1) |
| `MAX_PREFERENCES_PER_IDENTITY` | `20` | Upper bound for `min_preferences_met` filter validation |
| `ALERT_MAX_TRACKED_JOBS` | `500` | Maximum tracked jobs persisted per snapshot (invalid/non-positive falls back to `500`) |
| `ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE` | `10` | Per-user alert snapshot-scan rate limit per minute |
| `ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY` | `100` | Per-user alert snapshot-scan rate limit per day |

## Tests

`handlers_test.go` covers verified-email and cap guards (including concurrent cap safety), validation bounds, snapshot seeding, snapshot-scan rate limiting/fail-open and non-filter bypass, partial updates, snapshot reset only on filter changes, cadence/enable scheduling, cross-user isolation, list/delete behavior, identity cleanup, authentication, and store errors. `snapshot_guard_test.go` covers env resolution and Redis minute/day windows with TTLs using miniredis.
