# Jobs Domain Specification

This file is the authoritative reference for job handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints:
- GET /api/job-descriptions (user JWT)
- GET /api/job-descriptions/stream (user JWT)
- GET /api/job-descriptions/:id (user JWT)
- GET /api/job-preference-scores (user JWT)
- POST /api/admin/job-descriptions (admin JWT)
- PUT /api/admin/job-descriptions/:id (admin JWT)
- DELETE /api/admin/job-descriptions/:id (admin JWT)
- POST /api/job-descriptions/:id/score (user JWT)
- POST /api/job-descriptions/:id/check (user JWT)

Write access:
- Global `job-descriptions` mutations are admin-only and must be called through `/api/admin/*`.
- `source_url` on admin create/update is optional, max 2048 chars, must be absolute `http`/`https`, and must not contain credentials, private/internal hosts, or non-public IP literals.

## Model Contract

### JobDescription

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `id` | `_id` | `string` | Hex ObjectID; omitted on insert |
| `company_id` | `company` | `string` | Hex ObjectID ref to `companies`. BSON key is `company`, not `company_id` |
| `company_info` | `companyInfo` | `Company` | Populated by `$lookup` aggregation |
| `title` | `title` | `string` | Normalized job title |
| `description` | `description` | `string` | Full job description body |
| `location` | `location` | `string` | Free-form location string |
| `platform` | `platform` | `string` | Source platform, for example `ashby` or `lever` |
| `external_job_id` | `external_job_id` | `string` | Platform-native stable job id |
| `source_url` | `source_url` | `string` | Canonical URL for the job |
| `created_at` | `created_at` | Timestamp object | `{ "seconds": <unix>, "nanos": 0 }` |
| `updated_at` | `updated_at` | Timestamp object | `{ "seconds": <unix>, "nanos": 0 }` |

Storage note:
- API JSON uses string ids (`company_id`), but new Mongo writes for relation fields should use ObjectID values.
- Read paths must remain tolerant of legacy string reference storage.

### JobPreferenceScore

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `id` | `_id` | `string` | Hex ObjectID; omitted on insert |
| `job_id` | `job_id` | `string` | Hex ObjectID ref to `job-descriptions` |
| `identity_id` | `identity_id` | `string` | Hex ObjectID ref to `identities` |
| `preference_scores` | `preference_scores` | `[]PreferenceScore` | Embedded per-preference score results |
| `scoring_status` | `scoring_status` | `string` | One of `queued`, `scored`, `failed`, `skipped` |
| `weighted_score` | `weighted_score` | `number` | Deterministic aggregate for one `(job_id, identity_id)` pair |
| `weighted_score_available` | `weighted_score_available` | `boolean` | `false` means aggregate is N/A because no preference had enough evidence |

One `JobPreferenceScore` document exists per `(job_id, identity_id)` pair.

### PreferenceScore

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `preference_key` | `preference_key` | `string` | Stable preference identifier |
| `preference_guidance` | `preference_guidance` | `string` | Human-friendly guidance snapshot used to detect stale per-preference scores |
| `preference_weight` | `preference_weight` | `number` | Weight snapshot used in deterministic ranking and aggregate recomputation |
| `score` | `score` | `integer` | AI-generated score from 0 to 5 when available; `0` when marked N/A |
| `score_available` | `score_available` | `boolean` | `false` means not enough information to judge this preference |
| `scored_at` | `scored_at` | Timestamp object | `{ "seconds": <unix>, "nanos": 0 }` |

### TopJobList

Materialized per-identity ranked feed stored in the per-user DB collection `top-job-lists`.

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `identity_id` | `identity_id` | `string` | Hex ObjectID ref to `identities`; unique per collection |
| `entries` | `entries` | `object[]` | Ordered entries, capped at `TOP_JOBS_LIMIT` (default `100`) |
| `schema_version` | `schema_version` | `integer` | Current schema is `2` |
| `version` | `version` | `integer` | Optimistic concurrency version, incremented on each write |
| `updated_at` | `updated_at` | Timestamp object | Last write time |

Each entry contains `job_id`, a `score` snapshot of the `JobPreferenceScore` document (including `preference_scores`), and a normalized `job` snapshot of the `JobDescription` including `company_info`.

TopJobList rules:
- Only jobs with a `job-preference-scores` doc where `scoring_status = scored` and `weighted_score_available = true`, and a `job-descriptions` doc that is not closed (`is_open != false`), are eligible.
- Ordering matches the default score-desc sort: `weighted_score` desc, non-N/A preference count desc, job `updated_at` desc, `job_id` desc.
- Single-job scoring updates only that job's entry incrementally (insert/reorder/remove; no-op when outside the limit). A full rebuild is used only for missing/legacy/empty lists, preference updates, and backfill. Lists may shrink below the limit when an entry is removed because the previous #101 is not promoted.
- Job retire/delete flows remove matching entries directly. Legacy documents with only `job_ids` are treated as missing by the fast path and fall back to the full query path until backfilled.
- An idempotent backfill populates or migrates existing data via `scripts/backfill_top_job_lists.py` (also available through `make backfill-top-job-lists`).

Proto-first rule:
- `JobDescription` and `JobPreferenceScore` should become canonical proto-backed schema once added to `common.proto`.

## HTTP Contract

Common rules:
- Auth required for all endpoints in this domain.
- `:id` must be a MongoDB hex ObjectID string.

### GET /api/job-descriptions
Query params:
- `page` optional positive integer, default `1`
- `page_size` optional integer in `[1,100]`, default `25`
- `identity_id` optional hex ObjectID string; when set, scores are scoped to that identity and unscored jobs remain visible
- `company_id` optional hex ObjectID string
- `search` optional free-text query applied to job title, company name, and description
- `score_threshold` optional number, default `0`; only jobs with a weighted score greater than or equal to this value are returned
- `min_preferences_met` optional non-negative integer; when greater than `0`, only jobs whose score document has at least that many non-N/A preferences (`score_available != false`) are returned
- `remote_only` optional boolean, default `false`
- `hide_closed` optional boolean, default `false`; when `true`, jobs with `is_open: false` are excluded
- `sort_by` optional enum: `score`, `created_at`, `updated_at`, `title`, `company` (default `score`)
- `sort_dir` optional enum: `asc`, `desc` (default `desc`)

Fast path:
- When the query represents the default identity-scoped ranked feed (`identity_id` present, no `company_id`, no `search`, `score_threshold=0`, `min_preferences_met=0`, `remote_only=false`, `hide_closed=false`, `sort_by=score`, `sort_dir=desc`), the handler reads the matching `top-job-lists` document, slices `entries` for the requested page, and returns each entry's embedded `job` snapshot with an added `score` field. No job/company lookup is performed.
- `total_count` is the number of entries in the (at most `TOP_JOBS_LIMIT`) materialized list after read-time filtering of closed snapshots.
- If the list document is missing, legacy (`entries` absent), or the fast path fails, the handler falls back to the full query path.
- Any non-default filter, search, or sort parameter uses the full query path; each returned item also includes an embedded `score` field from the loaded score map.
- Legacy company `field`, `field_id`, `fieldInfo`, and `field_info` metadata is ignored and stripped from returned company snapshots; it never hides jobs from a selected identity.

Response `200`: paginated score-neutral jobs payload.

```json
{
	"items": [
		{
			"id": "<hex>",
			"company_id": "<hex>",
			"company_info": { "id": "<hex>", "name": "Acme" },
			"title": "Backend Engineer",
			"description": "...",
			"location": "Remote",
			"platform": "ashby",
			"external_job_id": "123",
			"source_url": "https://example.com/jobs/123",
			"created_at": { "seconds": 1711234567, "nanos": 0 },
			"updated_at": { "seconds": 1711234567, "nanos": 0 }
		}
	],
	"page": 1,
	"page_size": 25,
	"total_count": 240,
	"total_pages": 10,
	"has_next_page": true,
	"has_prev_page": false
}
```

Response `400` for invalid query params.

### GET /api/job-descriptions/:id

Response `200`: single score-neutral `JobDescription` with `company_info`.

Response `404`:

```json
{ "error": "Job description not found" }
```

### POST /api/admin/job-descriptions

Auth: admin JWT.

Request:

```json
{
	"company_id": "<hex or omit>",
	"company_name": "<string or omit when company_id is set>",
	"title": "string",
	"description": "string",
	"location": "string",
	"platform": "string",
	"external_job_id": "string",
	"source_url": "string"
}
```

Behavior:
- If `company_id` is present, the handler links to that company.
- If `company_id` is absent and `company_name` is present, the handler resolves or creates the company.

Response `201`: created `JobDescription`.

### PUT /api/admin/job-descriptions/:id

Auth: admin JWT.

Request:

```json
{
	"company_id": "<hex or omit>",
	"title": "string",
	"description": "string",
	"location": "string",
	"platform": "string",
	"external_job_id": "string",
	"source_url": "string"
}
```

Response `200`:

```json
{ "message": "Job description updated successfully" }
```

### DELETE /api/admin/job-descriptions/:id

Auth: admin JWT.

Response `200`:

```json
{ "message": "Job description deleted successfully" }
```

Behavior:
- removes the deleted job id from the caller's `top-job-lists` documents.

### POST /api/job-descriptions/:id/score

Request body (required):

```json
{
	"identity_id": "<hex ObjectID>"
}
```

Behavior:
- `identity_id` is mandatory and must be a valid MongoDB hex ObjectID string.
- `identity_id` must exist in the authenticated user's per-user `identities` collection. If it is absent (including another tenant's identity), return `404` with `{ "error": "Identity not found" }` and do not enqueue. If the ownership lookup fails, return `500` and do not enqueue.
- The validated `identity_id` is always forwarded in the `job_scoring_queue` payload and canonical sorted-set member.
- Per-user Redis fixed-window rate limits apply before enqueueing: `SCORING_RATE_LIMIT_PER_HOUR` (default `20`) and `SCORING_RATE_LIMIT_PER_DAY` (default `100`). Denied requests return `429 Too Many Requests` with `Retry-After`, `retry_after_seconds`, and `{ "error": "Scoring rate limit exceeded" }` without enqueueing. Guard errors fail open; queue errors still fail with `500`.
- The handler enqueues with `ZADD NX`; an already-waiting identical message is idempotent and still returns `200`.

Response `200`:

```json
{ "message": "Scoring queued successfully" }
```

Response `404`:

```json
{ "error": "Identity not found" }
```

### POST /api/job-descriptions/:id/check

Request body (JSON):

```json
{ "identity_id": "<hex ObjectID>" }
```

Required fields: `identity_id` (valid hex ObjectID). Returns `400` if missing or invalid.
The identity must exist in the authenticated user's per-user `identities` collection; otherwise return `404` with `{ "error": "Identity not found" }` and do not enqueue. Ownership lookup failures return `500` and do not enqueue.

Per-user Redis fixed-window rate limiting applies before enqueueing: `RETIREMENT_CHECK_RATE_LIMIT_PER_HOUR` (default `15`). Denied requests return `429 Too Many Requests` with `Retry-After`, `retry_after_seconds`, and `{ "error": "Retirement check rate limit exceeded" }` without enqueueing. Guard errors fail open; queue errors still fail with `500`.

Queueing is deduplicated with a per-job Redis cooldown key `coverletter:retirement-check:cooldown:<job_id>` set atomically with the `RPUSH` for `RETIREMENT_CHECK_COOLDOWN_SECONDS` (default `3600`). A request for a job whose cooldown TTL is positive is a no-op and still returns `202`.

Response `202`:

```json
{ "message": "Check queued successfully" }
```

### GET /api/job-descriptions/stream

Auth required. Long-lived SSE (`text/event-stream`) connection.

Event name: `job-update`

SSE data payload:

```json
{
	"job_id": "<hex ObjectID of the checked or updated job>",
	"workflow_id": "enrichment_retiring_jobs",
	"workflow_run_id": "<workflow run identifier>",
	"emitted_at": { "seconds": <unix>, "nanos": 0 }
}
```

### GET /api/job-preference-scores

Query params:
- `job_id` optional hex ObjectID string
- `identity_id` optional hex ObjectID string

Response `200`: array of `JobPreferenceScore` filtered by query params.

Response usage contract:
- clients must treat `weighted_score` as the primary aggregate ranking indicator;
- clients must render the embedded `preference_scores` breakdown for preference-level visibility.

Ranking semantics:
- AI writes per-preference scores only.
- The application computes weighted aggregate deterministically from preference weights.
- Aggregate score is persisted only on the matching `job-preference-scores` document.
- A per-preference score is reusable only when the stored `preference_guidance` snapshot matches the current identity preference guidance for the same `preference_key`.
- If guidance changed for one preference key, only that embedded preference score is recomputed; other preference entries remain reusable.
- `weighted_score` must be recomputed and persisted whenever `preference_guidance`, `preference_weight`, or `preference_scores` membership changes.
- When an identity preference is removed, matching embedded entries are removed from `preference_scores` by `preference_key`, then `weighted_score` is recomputed.
- Embedded entries with `score_available=false` are treated as N/A and excluded from weighted aggregation.
- Score sorting breaks ties on equal `weighted_score` by the number of non-N/A preferences on the score document (descending for `sort_dir=desc`, ascending for `sort_dir=asc`).
- If no embedded preference score is available after filtering N/A entries, `weighted_score_available` is set to `false`.
- If `preference_scores` becomes empty for a document, `scoring_status` is set to `skipped` and `weighted_score` is set to `0`.

## Queue And Channel Contracts

### Queue: `job_scoring_queue`

Env var: `JOB_SCORING_QUEUE_NAME` (default `job_scoring_queue`)

Data type: Redis sorted set (`ZSET`).

Consumer: Python `ai_scorer`, using `BZPOPMIN` to pop the oldest member.

Produced by: `POST /api/job-descriptions/:id/score`, preference-change re-scoring in the identities domain, and automatic post-crawl enqueue.

Canonical member (compact JSON, sorted keys, no whitespace):

```json
{"identity_id":"<identity hex object id>","job_id":"<job description hex object id>","user_id":"<jwt sub>"}
```

Score: enqueue timestamp in Unix milliseconds.

Enqueue operation: `ZADD job_scoring_queue NX <timestamp_ms> <canonical_member>`. A result of `0` means an identical message is already waiting and is treated as an idempotent duplicate; the HTTP producer still succeeds.

Payload before canonicalization:

```json
{
	"user_id": "<jwt sub>",
	"job_id": "<job description hex object id>",
	"identity_id": "<identity hex object id>"
}
```

Rules:
- Missing `user_id`, `job_id`, or `identity_id` makes the message invalid and it is dropped with an error log.
- `identity_id` is mandatory for API-triggered and crawler-triggered scoring messages.
- Re-crawl updates enqueue the job for rescoring; while an identical message is still waiting, `ZADD NX` suppresses the duplicate without changing its position.
- Duplicate suppression applies only while the message is queued; once popped by the worker, a later request may enqueue it again.
- Jobs missing scoring prerequisites may be marked `skipped` and not enqueued.
- Queue depth reporting for this key uses `ZCARD`, not `LLEN`.
- Scoring worker derives per-user DB name from `user_id` and reads global job/company data from `cover_letter_global`.
- API scoring rate-limit keys: `coverletter:job-scoring:rate:hour:<user_id>` and `coverletter:job-scoring:rate:day:<user_id>` (both with window TTLs). Retirement-check rate key: `coverletter:retirement-check:rate:hour:<user_id>` (hour TTL).

### Queue: `enrichment_retiring_jobs_queue`

Env var: `CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME` (default `enrichment_retiring_jobs_queue`)

Consumer: Python `web_crawler` `enrichment_retiring_jobs` worker.

Produced by: `POST /api/job-descriptions/:id/check`

Payload:

```json
{
	"user_id": "<jwt sub>",
	"job_id": "<job description hex object id>",
	"identity_id": "<hex ObjectID>"
}
```

Produces rules:
- Producers (`POST /api/job-descriptions/:id/check` and `alerter` retirement-check publishing) use an atomic Redis Lua operation: if the per-job cooldown key exists with a positive TTL, no message is pushed; otherwise the payload is `RPUSH`ed and the cooldown key is set with TTL `RETIREMENT_CHECK_COOLDOWN_SECONDS` (default `3600`). Thus duplicate pending checks and checks within the cooldown window are suppressed.

Worker rules:
- Missing `user_id`, `job_id`, or `identity_id` makes the message invalid and it is dropped with a warning log.
- Worker probes `source_url`; on HTTP 404 the job is marked closed (`is_open=false`).
- If job remains closed for more than 60 days, it is deleted.
- After probing, the worker checks `job-preference-scores` in the per-user DB for a score with `(job_id, identity_id)`. If no doc exists, or `scoring_status` is `failed` or `skipped`, the job is enqueued to the `job_scoring_queue` sorted set with `ZADD NX`.

### Channel: `job_update_channel`

Env var: `JOB_UPDATE_CHANNEL_NAME` (default `job_update_channel`)

Publisher: Python `enrichment_retiring_jobs` worker.

Consumer: Go API SSE relay on `GET /api/job-descriptions/stream`.

Payload:

```json
{
	"job_id": "<hex ObjectID of the checked or updated job>",
	"workflow_id": "enrichment_retiring_jobs",
	"workflow_run_id": "<workflow run identifier>",
	"emitted_at": { "seconds": <unix>, "nanos": 0 }
}
```

Rules:
- Published once per successful job retirement run (`completed`).
- UI reloads `GET /api/job-descriptions/:id` for the matching `job_id`.

## Implementation

- Canonical behavior is implemented in `domains/jobs/handlers.go`.


