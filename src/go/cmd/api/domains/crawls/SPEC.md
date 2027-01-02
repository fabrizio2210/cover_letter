# Crawls Domain Specification

This file is the authoritative reference for crawl/scoring progress handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints (user JWT via `JWT_SECRET`):
- POST /api/crawls
- GET /api/crawls/active
- GET /api/crawls/activity-summary
- GET /api/crawls/last-run/workflow-stats
- GET /api/crawls/workflow-cumulative-jobs
- GET /api/crawls/stream
- GET /api/scoring/active
- GET /api/scoring/stream

Owned admin telemetry endpoints (admin JWT via `ADMIN_JWT_SECRET`, `role == "admin"`):
- GET /api/admin/crawls/activity-summary
- GET /api/admin/crawls/last-run/workflow-stats
- GET /api/admin/crawls/workflow-cumulative-jobs
- GET /api/admin/crawls/heuristic-careers-summary
- GET /api/admin/crawls/job-discovery-summary
- GET /api/admin/crawls/workflow-runs

## HTTP Contract

Common rules:
- Auth required for all endpoints in this domain.
- Long-lived stream endpoints use `text/event-stream`.

### POST /api/crawls

Request:

```json
{ "identity_id": "<hex>" }
```

Behavior:
- Validate that the target identity exists and has a non-empty `roles` list (otherwise return `400`).
- Check active-crawl conflict against shared Redis active-run state (`coverletter:crawler:active_identity:<identity_id>`) and `crawlHub` blocking snapshots.
  - Blocking scope for this conflict check includes parent lifecycle snapshots (`queued`, `finalizing`) and active workflow snapshots with `workflow_id` prefix `crawler_`.
  - Active `enrichment_` workflow snapshots are background work and do not block manual crawl trigger requests.
  - Return `409` if an active blocking crawl already exists for the same `identity_id`.
- Generate `run_id` before enqueueing and include authenticated `user_id` (`JWT sub`) and `trigger_source = "manual"` in the `CrawlTriggerQueuePayload`.
- Enforce admission limits atomically in Redis before enqueueing (see **Throttling And Capacity Limits** below); denied requests return `429` or `503` without enqueueing or consuming rate budget.
- Enqueue onto `crawler_trigger_queue` (Redis Sorted Set `ZSET` + companion `<queue>:meta` hash) using an atomic Lua script with manual-tier score `now_ms` (lower than scheduled-tier scores `1_000_000_000_000_000 + now_ms`, so manual triggers always jump ahead of queued scheduled triggers):
  - If `(user_id, identity_id)` is not queued: add to ZSET and `:meta`, publish initial `queued` snapshot, and return `202`.
  - If `(user_id, identity_id)` is already queued in the scheduled tier (`score >= 1_000_000_000_000_000`): atomically promote its ZSET score to `now_ms` and mark `trigger_source = "manual"` without creating a duplicate entry, and return `202` with the existing `run_id`.
  - If `(user_id, identity_id)` is already queued in the manual tier: return `409` with the existing queued `run_id` and `status = "queued"`.

Response `202`:

```json
{
	"message": "Crawl queued successfully",
	"run_id": "<crawl run id>",
	"identity_id": "<hex>",
	"status": "queued"
}
```

Response `409`:

```json
{
	"error": "A crawl is already running for this identity",
	"run_id": "<active crawl run id>",
	"identity_id": "<hex>",
	"status": "running"
}
```

### GET /api/crawls/active

Response `200`: array of active or recently terminal crawl snapshots owned by the authenticated user.

Rules:
- Only snapshots whose `user_id` matches the authenticated JWT `sub` are returned.
- Latest server-side snapshot used to bootstrap UI after refresh.
- Multiple entries may exist for one `run_id` and `identity_id` when workflows run in parallel.
- Distinct contributions are preserved by `workflow_run_id`.
- Snapshot `user_id` is included in the response payload.
- Snapshots without a `user_id` are visible to admin telemetry only.

### GET /api/crawls/activity-summary

Response `200`: global queue depths and identity-scoped active workflows.

Query params:
- `identity_id` optional: filters active workflows to the selected identity, within the caller's own snapshots.

Rules:
- `active_workflows` includes only the authenticated user's crawl snapshots; passing another tenant's `identity_id` yields an empty list.
- Queue-depth values are global Redis results, not identity-scoped: `ZCARD` for sorted-set queues (`crawler_trigger_queue` and `job_scoring_queue`) and `LLEN` for all list-based queues.
- Activity summary queue depth keys include `crawler_trigger`, `crawler_ycombinator`, `crawler_hackernews`, `crawler_ats_job_extraction`, `crawler_levelsfyi`, `crawler_4dayweek`, `crawler_enrichment_ats`, `enrichment_heuristic_careers`, `enrichment_retiring_jobs`, and `job_scoring`.
- Active workflows include `queued` and `running` states.

### GET /api/crawls/last-run/workflow-stats

Response `200`: latest completed workflow stats for dashboard visibility.

Rules:
- Identity-agnostic endpoint.
- Includes only workflows with id prefix `crawler_`.
- Stable order: `crawler_ycombinator`, `crawler_hackernews`, `crawler_levelsfyi`, `crawler_4dayweek`, `crawler_ats_job_extraction`.
- Reads persisted `stats.crawler_workflow_last_runs.last_completed_by_workflow` first; falls back to the in-memory crawl hub when the document is missing, has no completed runs, or the read fails.
- Per-workflow items include existing `discovered_jobs` and `discovered_companies` plus additive `inserted_jobs`, `updated_jobs`, `inserted_companies`, `updated_companies`, `run_id`, `completed_at`, `duration_ms`, and `status` when persisted. Hub fallback items have zero split counters and no persisted metadata.
- `completed_at` is the latest completion timestamp across returned workflows.
- If nothing has completed yet: `{ "completed_at": null, "workflows": [] }`.

### GET /api/crawls/workflow-cumulative-jobs

Response `200`: global cumulative discovered-job counters by crawler workflow.

Rules:
- Counters are global and persisted in `stats.crawler_workflow_cumulative_jobs`.
- Stable workflow order matches dashboard order.
- Each item includes legacy `discovered_jobs_cumulative` plus additive split fields `inserted_jobs_cumulative`, `updated_jobs_cumulative`, `discovered_companies_cumulative`, `inserted_companies_cumulative`, and `updated_companies_cumulative`. Missing maps decode as zero.
- Split counters begin with crawler runs recorded after the telemetry rollout; legacy totals remain unchanged.

### Admin Telemetry Endpoints (`GET /api/admin/crawls/*`)

Require a valid admin JWT (`ADMIN_JWT_SECRET`, `role == "admin"`). Missing or non-admin tokens return `401`/`403`.

- `GET /api/admin/crawls/activity-summary`: returns global Redis queue depths and currently active workflows across all users/runs, including legacy snapshots without `user_id` (same response shape as `GET /api/crawls/activity-summary`, without requiring a per-user JWT).
- `GET /api/admin/crawls/last-run/workflow-stats`: returns the latest completed `crawler_` workflow stats (same response shape and ordering as `GET /api/crawls/last-run/workflow-stats`).
- `GET /api/admin/crawls/workflow-cumulative-jobs`: returns global cumulative persisted discovery counters by `crawler_` workflow (same response shape and ordering as `GET /api/crawls/workflow-cumulative-jobs`).
- `GET /api/admin/crawls/heuristic-careers-summary`: returns heuristic careers discovery outcomes, top unsupported vendor hints (`top_missing_vendors`, with per-vendor `careers_page_found` for status `non_ats_careers_found` and `other_outcomes` for other statuses), and supported ATS counts from global `companies`.
- `GET /api/admin/crawls/job-discovery-summary`: returns a read-only live job-discovery health summary aggregated from global `companies` and `job-descriptions`:
  - `generated_at`: RFC3339 timestamp when the aggregation ran.
  - `live_inventory`: `open_jobs` (`is_open != false`), `closed_jobs` (`is_open == false`), `new_jobs_24h` / `new_jobs_7d` (`created_at.seconds` within window), and `companies_with_open_jobs` (distinct company references on open jobs).
  - `funnel`: `ats_resolved_companies` (`ats_provider` and `ats_slug` both present/non-empty), `ats_companies_with_open_jobs` (distinct ATS-resolved companies with at least one open job), and `open_jobs`.
  - `platforms`: open-job counts grouped by `platform`, sorted by count descending then platform ascending.
  - `operations`: `never_checked_companies` (no heuristic status), `due_retry_companies` (`next_retry_at <= now`), and `ats_companies_without_open_jobs`.
  - `zero_job_ats_companies`: up to 10 ATS-resolved companies with no open jobs (`name`, `ats_provider`, `ats_slug`), sorted by name ascending.
- `GET /api/admin/crawls/workflow-runs`: returns recent persisted crawler workflow run history from `stats.crawler_workflow_last_runs.history_by_workflow`, flattening all workflows, sorted by `completed_at` descending with stable tie-breaks, and defaulting to 20 results. Optional query params: `workflow_id` (exact workflow filter) and `limit` (positive integer clamped to 50; invalid values return `400`). Response is `{ "runs": [...] }` with `workflow_id`, `run_id`, `workflow_run_id`, `status`, `completed_at`, `duration_ms`, split/discovered job and company counts, `skipped`, `failed`, and optional `reason`. Missing history doc returns an empty `runs` array.

These endpoints power the admin-only **Admin Dashboard** (`/admin/dashboard`) and **Crawler Telemetry & Queues** views, allowing operational visibility to remain strictly under admin scope while user-facing views stay free of internal queue/workflow telemetry. At API startup, idempotent global indexes are ensured for Phase 1/2 aggregates (`job-descriptions`: open+created_at, open+platform, open+company; `companies`: ATS provider+slug, heuristic status+next_retry_at); index-ensure failures log a warning without blocking startup.

### GET /api/crawls/stream

Response `200`: SSE stream.

Event name: `crawl-progress`

Rules:
- Requires authenticated user JWT; missing/empty user context returns `401`.
- Delivers only crawl progress events whose `user_id` matches the authenticated JWT `sub`; events for other tenants and events without `user_id` are never delivered.
- Optional `identity_id` query parameter further restricts the stream to that owned identity.
- Clients may additionally filter by `identity_id`, `workflow_id`, and `workflow_run_id`.

### GET /api/scoring/active

Response `200`: array of active or recently terminal scoring snapshots owned by the authenticated user.

Rules:
- Only snapshots whose `user_id` matches the authenticated JWT `sub` are returned.
- Optional `identity_id` query filter applies only within the caller's snapshots.
- Snapshots without `user_id` are visible to admin telemetry only.

### GET /api/scoring/stream

Response `200`: SSE stream.

Event name: `scoring-progress`

Rules:
- Requires authenticated user JWT; missing/empty user context returns `401`.
- Delivers only scoring progress events whose `user_id` matches the authenticated JWT `sub`; events for other tenants and events without `user_id` are never delivered.
- Optional `identity_id` query parameter further restricts the stream to that owned identity.
- Shared UI widgets should prioritize crawl progress when both crawl and scoring are active.

## Throttling And Capacity Limits

Manual crawl admission (`POST /api/crawls`) is guarded atomically with the trigger-queue script:

| Variable | Default | Meaning |
|---|---|---|
| `CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR` | `3` | Accepted manual triggers per user per fixed hour window |
| `CRAWLER_MANUAL_RATE_LIMIT_PER_DAY` | `10` | Accepted manual triggers per user per fixed 24-hour window |
| `CRAWLER_MAX_QUEUED_MANUAL_CRAWLS` | `2` | Maximum manual-tier queued triggers per user |
| `CRAWLER_TRIGGER_QUEUE_MAX_DEPTH` | `500` | Maximum total entries (`ZCARD`) in `crawler_trigger_queue` |

Rules and responses:
- Duplicate manual triggers and scheduled→manual promotions do not increase `ZCARD`; duplicates keep the existing `409` behavior and consume no rate budget. Promotions consume budget and count toward the user's manual queue cap.
- Per-identity completion cooldown is stored at `coverletter:crawler:cooldown:<identity_id>` by crawler workflow completion (`CRAWLER_COMPLETION_COOLDOWN_SECONDS`, default `1800`). While its TTL is positive, manual triggers return `429` with `Retry-After` and `retry_after_seconds`.
- Exceeding hourly/daily limits returns `429` with `Retry-After` and `retry_after_seconds`. Exceeding the per-user queued manual cap returns `429` with the same fields. A saturated global trigger queue returns `503` with a retry hint. Denied requests do not enqueue.
- Rate counters use TTL-bound Redis keys `coverletter:crawler:manual:hour:<user_id>` and `coverletter:crawler:manual:day:<user_id>`. Redis failures do not enqueue and preserve existing failure semantics.

## Queue And Channel Contracts

### Queue: `crawler_trigger_queue`

Env var: `CRAWLER_TRIGGER_QUEUE_NAME` (default `crawler_trigger_queue`)

Data structure: Redis **Sorted Set (`ZSET`)** paired with companion Redis **Hash** `<CRAWLER_TRIGGER_QUEUE_NAME>:meta`.

Consumer: Python `web_crawler/dispatcher` service (enforces `CRAWLER_MAX_CONCURRENT_RUNS`, default `1`).

Produced by:
- `POST /api/crawls` (manual priority tier)
- `web_crawler/scheduler` periodic trigger service (scheduled priority tier)

ZSET member (deduplication key, canonical compact sorted-key JSON with no whitespace):

```json
{"identity_id":"<identity hex object id>","user_id":"<jwt sub>"}
```

ZSET score (priority-tiered Unix timestamp in milliseconds):
- Manual triggers (`POST /api/crawls`): `now_ms`
- Scheduled triggers (`scheduler`): `1_000_000_000_000_000 + now_ms` (`SCHEDULED_SCORE_OFFSET_MS = 10^15`)

Companion metadata hash (`<CRAWLER_TRIGGER_QUEUE_NAME>:meta`, field = canonical ZSET member string, value = serialized `CrawlTriggerQueuePayload`):

```json
{
	"user_id": "<jwt sub>",
	"run_id": "<server- or scheduler-generated crawl run id>",
	"identity_id": "<identity hex object id>",
	"requested_at": { "seconds": 1711234567, "nanos": 0 },
	"trigger_source": "manual"
}
```

Rules:
- Missing `user_id`, `run_id`, or `identity_id` causes rejection.
- Deduplication is enforced per `(user_id, identity_id)` via ZSET membership; at most one pending trigger per identity exists in the queue at a time.
- Manual triggers jump ahead of queued scheduled triggers while FIFO ordering is preserved within each tier.
- Queue depth reporting uses `ZCARD` on `CRAWLER_TRIGGER_QUEUE_NAME`.
- Shared active-crawl state is stored in Redis (`coverletter:crawler:active_runs`, `coverletter:crawler:active_identity:<identity_id>`, and `coverletter:crawler:active_run:<run_id>:workflows`) and checked by API, scheduler, and dispatcher.
- Active duplicate run for same identity emits terminal `rejected` progress with reason `already_running`.
- Worker must derive per-user DB access from `user_id` and must not accept alternate user-controlled DB names.
- All producers must publish the same `CrawlTriggerQueuePayload` shape (defined in `common.proto`); `trigger_source` is `"manual"` or `"scheduled"`.

### Channel: `crawler_progress_channel`

Env var: `CRAWLER_PROGRESS_CHANNEL_NAME` (default `crawler_progress_channel`)

Publisher: Python `web_crawler`.

Consumer: Go API relay to `GET /api/crawls/stream`.

Payload:

```json
{
	"run_id": "<crawl run id>",
	"workflow_run_id": "<workflow execution attempt id>",
	"workflow_id": "crawler_ycombinator",
	"identity_id": "<identity hex object id>",
	"user_id": "<jwt sub>",
	"status": "queued",
	"workflow": "queued",
	"message": "Waiting for worker pickup",
	"estimated_total": 100,
	"completed": 0,
	"percent": 0,
	"started_at": null,
	"updated_at": { "seconds": 1711234567, "nanos": 0 },
	"finished_at": null,
	"reason": ""
}
```

Status values:
- `queued`
- `running`
- `completed`
- `failed`
- `rejected`

Rules:
- `percent` is integer 0..100.
- `started_at` is set on first `running` event.
- `finished_at` is set on terminal states.
- Most recent event per `workflow_run_id` is authoritative.
- Producers must populate `user_id` from the trigger/dispatch or job-retire payload; events with an empty `user_id` are hidden from user streams/state and remain visible to admin telemetry only.

### Channel: `scoring_progress_channel`

Env var: `SCORING_PROGRESS_CHANNEL_NAME` (default `scoring_progress_channel`)

Publisher: Python `ai_scorer`.

Consumer: Go API relay to `GET /api/scoring/stream`.

Payload:

```json
{
	"run_id": "<scoring run id>",
	"identity_id": "<identity hex object id>",
	"user_id": "<jwt sub>",
	"status": "running",
	"message": "Scoring in progress",
	"estimated_total": 24,
	"completed": 7,
	"percent": 29,
	"started_at": { "seconds": 1711234567, "nanos": 0 },
	"updated_at": { "seconds": 1711234600, "nanos": 0 },
	"finished_at": null,
	"reason": ""
}
```

Status values:
- `running`
- `completed`
- `failed`

Rules:
- `percent` is integer 0..100.
- New scoring runs start from 0%.
- Most recent event per `run_id` is authoritative.
- The scorer must populate `user_id` from the scoring queue message; events with an empty `user_id` are hidden from user streams/state and remain visible to admin telemetry only.

## Implementation

- Canonical behavior is implemented in `domains/crawls/handlers.go`.


