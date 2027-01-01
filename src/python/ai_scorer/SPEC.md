# AI Scorer Specification

**This file is the authoritative reference for the Python scoring worker.**
Agents editing `ai_scorer.py` or related files in this folder MUST consult this file before making changes.

It exists to prevent contract drift between the Go API, Redis queue payloads, MongoDB scoring documents, and the Python scoring worker implementation.

> Shared references: `ai_scorer.py`, `../../go/cmd/api/SPEC.md`, `../../go/internal/proto/common/common.proto`, `../../../spec.md`

---

## 1. Purpose and Scope

The `ai_scorer` service consumes job-scoring jobs from Redis, evaluates job/preference fit via the Gemini Decisions API (`POST /v1beta/decisions`) using non-autoregressive batched per-job requests, and persists per-preference scores plus deterministic aggregate ranking data into MongoDB.

This document covers:
- runtime behavior of the Python scoring worker;
- environment variables required by the worker;
- Redis queue contracts consumed by the worker;
- MongoDB collections and fields read or written by the worker;
- decision request construction, probability parsing, and hierarchical decoding;
- scoring lifecycle transitions.

This document does **not** define:
- HTTP routes or frontend behavior;
- crawler extraction behavior;
- email delivery behavior;
- authentication behavior.

---

## 2. Runtime and Entry Point

| Item | Value |
|---|---|
| Language | Python |
| Main file | `ai_scorer.py` |
| Entry point | `main()` |
| Queue pattern | Redis sorted-set `BZPOPMIN` consumer |
| Database | MongoDB |
| AI provider | Gemini Decisions API (`POST /v1beta/decisions` via `httpx`) |
| Job execution model | Worker pool; each worker is assigned one dequeued job payload at a time |

The worker runs as a long-lived process. A queue consumer dispatches dequeued jobs to a bounded worker pool.

Concurrency model:
- queue-level assignment is per job (`job_id`) payload;
- each worker processes one job at a time;
- total concurrent job executions are bounded by `AI_SCORER_PARALLELISM`;
- each worker maintains its own HTTP client connection pool to the Gemini Decisions API and sends at most one batched request per job for all stale or missing preferences (zero API calls when all enabled preferences are cached with unchanged guidance).

High-level flow:
1. Pop the oldest JSON payload from the Redis sorted-set queue with `BZPOPMIN`.
2. Validate the payload shape.
3. Resolve required MongoDB context for scoring.
4. Load any existing `job-preference-scores` document and partition enabled preferences into reusable (unchanged `preference_guidance`) vs. stale/missing.
5. If any preferences need scoring, normalize the job description markdown and send one batched Gemini Decisions API request containing `noul` (evidence availability) and `score` (`0..5` rubric) questions for all stale/missing preferences.
6. Parse calibrated class probabilities and apply hierarchical decoding (`p(na) >= AI_SCORER_NA_THRESHOLD` → N/A; otherwise numeric `argmax` over `0..5`).
7. Persist merged per-preference scores.
8. Compute deterministic aggregate ranking from stored scores and weights.
9. Update job scoring fields, lifecycle status, and scoring progress.

---

## 3. Environment Variables

| Variable | Default | Required | Used for |
|---|---|---|---|
| `REDIS_HOST` | `localhost` | No | Direct Redis connection (dev/local) |
| `REDIS_PORT` | `6379` | No | Direct Redis port (dev/local) |
| `REDIS_SENTINELS` | none | No | Comma-separated Redis Sentinel endpoints (`host:port,...`); takes precedence over `REDIS_HOST`/`REDIS_PORT` in production |
| `REDIS_MASTER_NAME` | `coverletter-redis` | No | Redis Sentinel master name |
| `JOB_SCORING_QUEUE_NAME` | `job_scoring_queue` | No | Scoring queue name |
| `SCORING_PROGRESS_CHANNEL_NAME` | `scoring_progress_channel` | No | Redis channel used to publish scoring progress snapshots |
| `MONGO_HOST` | `mongodb://localhost:27017/` | Yes | MongoDB connection URI |
| `GEMINI_TOKEN` | none | Yes in normal mode | Gemini API key (exported from `COVERLETTER_GEMINI_TOKEN` secret in production; `GEMINI_API_KEY` accepted as fallback) |
| `GEMINI_DECISION_MODEL` | `gemini-decision-2` | No | Gemini Decisions model name (optional leading `models/` prefix is stripped) |
| `GEMINI_DECISION_BASE_URL` | `https://generativelanguage.googleapis.com` | No | Base URL for the Gemini Decisions API |
| `GEMINI_DECISIONS_PATH` | `/v1beta/decisions` | No | Endpoint path for the Decisions API |
| `GEMINI_DECISION_TIMEOUT_SECONDS` | `60` | No | Per-request HTTP timeout in seconds |
| `GEMINI_DECISION_MAX_RETRIES` | `3` | No | Maximum retry attempts on transient HTTP `429`, `5xx`, or transport failures |
| `AI_SCORER_NA_THRESHOLD` | `0.5` | No | Hierarchical N/A gate threshold in `[0.0, 1.0]` (`p(na) >= threshold` decodes as `score_available=false`) |
| `AI_SCORER_MAX_DESCRIPTION_CHARS` | none | No | Optional upper character cap applied to normalized job descriptions before sending to the Decisions API (production sets `12000`) |
| `AI_SCORER_MAX_PREFERENCES` | `20` | No | Maximum enabled identity preferences scored per job before calling the Decisions API |
| `AI_SCORER_MAX_GUIDANCE_CHARS` | `500` | No | Maximum preference guidance characters sent to the Decisions API and stored in preference snapshots |
| `AI_SCORER_PARALLELISM` | `1` | No | Worker-pool size (maximum number of jobs processed in parallel) |
| `AI_SCORER_GEMINI_DAILY_REQUEST_LIMIT` | `500` | No | Global UTC-day ceiling on Gemini HTTP request attempts across all scorer workers/replicas |
| `AI_SCORER_GEMINI_DAILY_TOKEN_LIMIT` | `2000000` | No | Global UTC-day Gemini token usage ceiling; future requests are deferred once recorded usage reaches the limit |
| `AI_SCORER_TEST_MODE` | `0` | No | If `1`, disable real Gemini Decisions API calls and use deterministic fake responses |
| `TOP_JOBS_LIMIT` | `100` | No | Maximum number of ordered job ids stored per identity in `top-job-lists` |

Rules:
- If `AI_SCORER_TEST_MODE=1`, the worker must start and run without `GEMINI_TOKEN` (or `GEMINI_API_KEY`) and without outbound network access.
- If `AI_SCORER_TEST_MODE!=1`, missing `GEMINI_TOKEN` (and `GEMINI_API_KEY`) is a fail-fast startup error.
- `AI_SCORER_NA_THRESHOLD` must be a finite float in `[0.0, 1.0]`; invalid values are a startup error.
- `AI_SCORER_MAX_PREFERENCES` and `AI_SCORER_MAX_GUIDANCE_CHARS` must be positive integers; invalid values are a startup error.
- Enabled preferences beyond `AI_SCORER_MAX_PREFERENCES` are ignored, and guidance longer than `AI_SCORER_MAX_GUIDANCE_CHARS` is truncated before prompt construction and snapshot persistence/cache comparison.
- `AI_SCORER_PARALLELISM` must be an integer greater than zero; invalid values fall back to `1`.
- `AI_SCORER_GEMINI_DAILY_REQUEST_LIMIT` and `AI_SCORER_GEMINI_DAILY_TOKEN_LIMIT` must be positive integers; invalid values are a startup error.
- `GEMINI_DECISION_TIMEOUT_SECONDS` must be a positive number and `GEMINI_DECISION_MAX_RETRIES` must be a non-negative integer.
- Queue-level worker assignment remains per job payload when `AI_SCORER_PARALLELISM > 1`; parallelism scales by concurrent jobs, while preferences within a job are batched into a single Decisions API request.
- Global reads use `cover_letter_global` (`job-descriptions`, `companies`).
- Per-user reads/writes use `cover_letter_<user_id>` (`identities`, `job-preference-scores`, `top-job-lists`).
- No local Ollama endpoint or embedding model configuration is used by the scoring worker.

---

## 3.1 Observability

The scorer exposes `/metrics`, `/healthz`, and `/readyz` on `METRICS_ADDR` (default `:9090`). It exports scoring job outcomes/duration, active jobs, last success/failure timestamps, invalid queue messages, Gemini request outcomes/duration/token usage, and scoring queue depth/age. Prompt text, job descriptions, and job/identity identifiers are never metric labels. See `docs/observability/SPEC.md`.

## 4. Responsibilities

The worker is responsible for:
- consuming jobs from the job scoring queue;
- resolving job/company/identity scoring context from MongoDB;
- scoring stored job descriptions against enabled weighted identity preferences;
- upserting one identity-scoring document per `(job_id, identity_id)` in `job-preference-scores` with embedded per-preference scores;
- computing weighted aggregate ranking deterministically;
- persisting identity-scoped aggregate fields and scoring lifecycle on `job-preference-scores` documents;
- refreshing the materialized per-identity `top-job-lists` document after every scoring outcome;
- publishing scoring-progress snapshots to Redis for API relay to frontend clients.

The worker is not responsible for:
- creating companies, identities, or job descriptions via HTTP;
- crawling job sources;
- sending emails;
- validating JWTs.

---

## 5. Redis Input Queue Contract

### 5.1 Queue Name

The worker consumes one Redis sorted-set queue:
- `job_scoring_queue`

This queue name may be overridden by `JOB_SCORING_QUEUE_NAME`.

Queue representation rules:
- The Redis key is a sorted set (`ZSET`).
- Each member is the canonical scoring payload: compact UTF-8 JSON with lexicographically sorted keys and no extra whitespace (`{"identity_id":"...","job_id":"...","user_id":"..."}`).
- The member score is the producer's enqueue timestamp in Unix milliseconds.
- Producers enqueue with `ZADD key NX <timestamp_ms> <canonical-payload>`. Duplicate messages already waiting in the queue are ignored without changing their original position.
- The worker consumes the oldest member with `BZPOPMIN key 30` and reads the member from the `(key, member, score)` reply.
- Queue depth reporting uses `ZCARD` on the sorted set.
- Deduplication applies while a message is waiting in the queue. After a worker pops a member, a later identical request may enqueue it again for rescoring.

Producer-side references:
- Go API `POST /api/job-descriptions/:id/score` producer;
- preference-change re-score producer in the Go API identities domain;
- crawler post-persistence enqueue flow when enabled.

### 5.2 Message Shape

Each scoring message is a UTF-8 JSON object.

```json
{
  "user_id": "<jwt sub>",
  "job_id": "<job description hex object id>",
  "identity_id": "<identity hex object id>"  // required
}
```

### 5.3 Semantics

- `job_id` is required and is the `job-descriptions._id` hex string.
- `user_id` is required and is used to derive per-user DB name.
- `identity_id` is required for all producer messages. The worker resolves identity directly by `_id` in the per-user DB.
- Messages missing `identity_id` are rejected during queue ingestion before scoring execution.
- When `identity_id` is present but does not resolve to a document in the per-user DB, the job is recorded as `skipped` with reason `identity_not_found` without any fallback.
- Jobs with `job-descriptions.is_open = false` are skipped without calling the decision provider. An existing score document with preference scores is preserved; otherwise the matching `job-preference-scores` document is recorded as `skipped` with reason `job_closed`. Jobs with missing or `true` `is_open` remain eligible for scoring.
- Enqueue order is oldest-first by sorted-set score; duplicate waiting messages do not increase queue cardinality.
- The worker produces one score per enabled preference.
- The aggregate ranking is not generated by AI output; it is computed deterministically after per-preference score persistence.

### 5.4 Validation Rules

- Invalid JSON messages are rejected and logged.
- Messages without `user_id`, `job_id`, or `identity_id` are rejected and logged.
- Messages whose `job_id` does not resolve to a job description are rejected and logged.
- Messages that cannot resolve scoring prerequisites must produce no job-level score writes; when an identity is resolved, the worker records `scoring_status = skipped` on the matching `job-preference-scores` document.
- Closed jobs (`is_open = false`) are skipped before any preference scoring or decision-provider call; existing preference scores are not overwritten.

### 5.5 Contract Ownership

If this payload changes, the following must be updated together:
- this file;
- `../../go/cmd/api/SPEC.md`;
- Go queue producer logic in API handlers;
- crawler scoring enqueue logic;
- Python queue consumer logic in `ai_scorer.py`.

### 5.6 Scoring Progress Output Contract

The worker publishes scoring progress snapshots to Redis channel:
- `scoring_progress_channel`

This channel name may be overridden by `SCORING_PROGRESS_CHANNEL_NAME`.

Payload shape:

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

Progress rules:
- Scoring progress is independent from crawl progress.
- Each scoring run starts from `0%`.
- `percent` is an integer in range `0..100`.
- Terminal statuses are `completed` and `failed`; terminal events include `finished_at`.
- Every progress event must include `user_id` from the scoring queue message; the API uses it to scope scoring state and SSE streams to the owning tenant. Empty `user_id` events are admin-only.
- Publish failures must be logged but must not terminate scoring-job processing.

---

## 6. MongoDB Contract

### 6.1 Collections Used

| Collection | Access | Purpose |
|---|---|---|
| `job-descriptions` (global DB) | read | Load jobs for scoring context |
| `companies` (global DB) | read | Resolve company linked to the job |
| `identities` (per-user DB) | read | Resolve identity from Redis payload `identity_id` |
| `job-preference-scores` (per-user DB) | insert/update/read | Persist one score document per `(job_id, identity_id)` with embedded preference scores, aggregate fields, and lifecycle status |
| `top-job-lists` (per-user DB) | read/update | One ordered list of up to `TOP_JOBS_LIMIT` eligible open jobs per identity with embedded `score` and `job`/`company_info` snapshots |

Top-job-list maintenance:
- after each scoring attempt that resolves an identity (success, failure, skipped, or closed job), incrementally apply only that job's latest state via `apply_scoring_to_top_job_list` in `top_jobs.py`: remove the old entry, insert/reorder if eligible, truncate to the limit, and skip the write when unchanged;
- full rebuild (`rebuild_top_job_list`) is used only when the list document is missing, legacy (`entries` absent), empty and receiving an eligible job, or during backfill/preference updates;
- eligibility requires `scoring_status = scored`, `weighted_score_available = true`, and an existing job with `is_open != false`;
- ordering matches the API default: `weighted_score` desc, non-N/A preference count desc, job `updated_at` desc, `job_id` desc;
- writes use an optimistic `version` compare-and-set; on conflict the single-job mutation is reapplied to the latest list;
- the `top-job-lists` collection has a unique index on `identity_id`.

### 6.2 Required Read Path for Job Scoring

The scoring flow resolves context in this order:
1. `job-descriptions._id` equals Redis payload `job_id`.
2. The job document references a company through BSON key `company`.
3. The identity document is resolved directly by `_id` equal to Redis payload `identity_id` in per-user `identities` (as required by Section 5.3; no fallback when `identity_id` is not found).
4. The identity document provides a `preferences` array.

Expected BSON keys used by the worker:

| Collection | BSON key | Meaning |
|---|---|---|
| `job-descriptions` | `title` | job title |
| `job-descriptions` | `description` | job description body |
| `job-descriptions` | `location` | location text |
| `job-descriptions` | `company` | company reference |
| `job-descriptions` | `is_open` | `false` marks a closed job to skip scoring |
| `identities` | `preferences` | weighted preference list |

### 6.3 Reference Storage Notes

The worker must tolerate legacy or mixed MongoDB data where relation fields are stored either as:
- `ObjectId`; or
- stringified ObjectID values.

For cross-service consistency, new upstream writes are expected to use `ObjectId` for relation fields. Mixed-type tolerance remains a read-compatibility requirement.

At minimum this applies to `jobs.company`. Legacy `field`, `field_id`, `fieldInfo`, and `field_info` keys may exist on company/identity documents and are ignored by the worker.

---

## 7. Persisted Job Scoring Document Shape

### 7.1 Required score-document fields (`job-preference-scores`)

| BSON key | Type | Notes |
|---|---|---|
| `job_id` | string | String form of `jobs._id` |
| `identity_id` | string | String form of `identities._id` |
| `preference_scores` | array | Embedded per-preference scores for this job/identity pair |
| `scoring_status` | string | One of `queued`, `scored`, `failed`, `skipped` |
| `weighted_score` | number | Deterministic weighted aggregate for this job/identity pair |
| `weighted_score_available` | boolean | `true` when `weighted_score` is computed from at least one available preference score; `false` when aggregate is N/A |

Each entry in `preference_scores` must include:

| BSON key | Type | Notes |
|---|---|---|
| `preference_key` | string | Stable key from identity preference |
| `preference_guidance` | string | Guidance snapshot used for cache-invalidation checks |
| `preference_weight` | number | Weight snapshot used for deterministic aggregate recomputation |
| `score` | integer | Integer score in range `0..5` when `score_available=true`; `0` when `score_available=false` |
| `score_available` | boolean | `false` means the scorer marked this preference as N/A due to insufficient evidence |
| `scored_at` | object | `{ "seconds": <unix>, "nanos": 0 }` |

Uniqueness rule:
- one document per `(job_id, identity_id)`;
- writes are performed as MongoDB upserts using this key pair.

Aggregate and lifecycle fields are stored on `job-preference-scores`, not on `job-descriptions`.

---

## 8. Decision Request & Decoding Contract

The worker calls `POST {GEMINI_DECISION_BASE_URL}{GEMINI_DECISIONS_PATH}` authenticated with the `x-goog-api-key: <GEMINI_TOKEN>` header (never logged).

### 8.1 Shared Job Input

Each batched job request sends the job posting once as `input`:

```text
Title: <job title>
Location: <job location>

Description:
<markdown-normalized job description>
```

Decision request inputs must include:
- job `title`;
- job `location`;
- markdown-normalized full job `description` (`normalize_description_markdown`, optionally capped at `AI_SCORER_MAX_DESCRIPTION_CHARS`);
- each stale/missing enabled preference's `guidance`.

Decision request inputs must exclude:
- `preference_key` (must not appear in question instructions or question IDs; correlate answers back to preferences using opaque positional indices such as `p0`, `p1`, ...);
- source platform;
- company name and company description;
- identity name and identity description;
- internal database IDs.

### 8.2 Batched Per-Preference Questions

For each stale or missing enabled preference at position `i`, the worker emits two structured questions in the same `questions` map:
- `p{i}__noul` (`type: "noul"`): applicability gate checking whether the posting provides meaningful evidence in its title, location, or description to evaluate the preference guidance (`true_description` vs. `false_description`).
- `p{i}__score` (`type: "score"`): 6-level ordinal rubric (`0..5`) sourced from `SCORING_SYSTEM_INSTRUCTION` in `scoring_prompt.py`, instructing the model to treat title and location as primary evidence and ignore generic boilerplate.

If `2 * len(stale_preferences)` exceeds the Decisions API per-request question limit (1,000 questions / 500 preferences), the worker chunks the questions across sequential requests sharing the same job `input`.

### 8.3 Probability Parsing & Hierarchical Decoding

For each scored preference:
1. Extract `p_available` from the `noul` answer (`answer.noul`, fallback `answer.confidence`, validated in `[0.0, 1.0]`) and compute `p_na = 1.0 - p_available`.
2. Normalize the `score` answer's `probabilities` over the 6 numeric classes `"0".."5"` to sum to `1.0`.
3. Reconstruct the joint 7-class distribution: `p(k) = (1.0 - p_na) * p_score(k)` for `k in {"0".."5"}`, and `p("na") = p_na`.
4. Apply hierarchical decoding:
   - if `p("na") >= AI_SCORER_NA_THRESHOLD`: persist `score_available = false` and `score = 0`;
   - otherwise: persist `score_available = true` and `score = argmax_{k in 0..5} p(k)`.

The worker must treat model output as per-preference evidence only. Weighted aggregate ranking is computed deterministically outside the model output.

---

## 9. Processing Flow

1. Receive a queue message with `user_id`, `job_id`, and `identity_id`.
2. Derive per-user DB from `user_id`.
3. Load the job description by `_id` from global `job-descriptions`.
4. Resolve company via `job-descriptions.company` in global DB.
5. Resolve identity directly by `identity_id` in per-user `identities`.
6. If `job-descriptions.is_open` is `false`, skip scoring without any decision-provider call: preserve existing preference scores when present, otherwise record `scoring_status = skipped`, log reason `job_closed`, and advance scoring progress.
7. Keep only enabled preferences from `identities.preferences`, cap them to `AI_SCORER_MAX_PREFERENCES` in document order, and truncate guidance to `AI_SCORER_MAX_GUIDANCE_CHARS` characters.
8. Load any existing `job-preference-scores` document for `(job_id, identity_id)` to evaluate reusable per-preference entries.
8. Partition enabled preferences into reusable vs. stale/missing:
   - if an existing entry with the same `preference_key` exists and its stored `preference_guidance` exactly matches the current identity preference `guidance`, reuse its `score`, `score_available`, and `scored_at` while updating `preference_weight` to the current weight snapshot;
   - collect all remaining (missing or guidance-changed) enabled preferences into `to_score`.
9. Score `to_score` (if non-empty):
   - if `to_score` is empty, make **zero** Gemini Decisions API calls;
   - otherwise, normalize the job description markdown, send one batched Gemini Decisions API request covering all preferences in `to_score` (chunked only if exceeding API question limits), parse and hierarchically decode each answer, and construct fresh embedded entry snapshots (`preference_key`, `preference_guidance`, `preference_weight`, `score`, `score_available`, `scored_at`);
   - merge reused and newly scored entries in enabled-preference order.
10. Upsert one `job-preference-scores` document for `(job_id, identity_id)` containing the merged embedded per-preference scores.
11. Recompute `weighted_score` deterministically from stored embedded preference scores where `score_available=true`, using their stored `preference_weight` values.
12. Persist recomputed `weighted_score` on the same `job-preference-scores` document before terminal status write.
13. Persist `weighted_score_available=false` when no embedded preference score is available (all are N/A).
14. Update the same `job-preference-scores` document with terminal `scoring_status`.
15. Incrementally update the identity's materialized `top-job-lists` `entries` for this job (`score`/`job` snapshots, `version`, `updated_at`).
15. Publish scoring-progress updates for run start, incremental completion, and terminal state.

Weighted aggregate recomputation trigger rules:
- `weighted_score` must be recomputed and persisted whenever any embedded preference entry is inserted, updated, or removed.
- `weighted_score` must be recomputed and persisted whenever `preference_weight` changes for any embedded preference entry.
- `weighted_score` recomputation is deterministic and must not depend on model output format.
- Preference entries marked `score_available=false` (N/A) must not contribute to aggregate weighting.

Scoring lifecycle expectations:
- Allowed values on score documents: `queued`, `scored`, `failed`, `skipped`.
- Set `scoring_status = scored` only after per-preference writes and aggregate update succeed.
- Set `scoring_status = skipped` when prerequisites are missing or the job is closed and no existing preference scores need preserving.
- Set `scoring_status = failed` on processing errors after dequeue where scoring cannot complete.

---

## 10. Test Mode

When `AI_SCORER_TEST_MODE=1`:
- the worker must not require `GEMINI_TOKEN` (or `GEMINI_API_KEY`) and must not make outbound HTTP requests;
- the worker still consumes real Redis messages, executes per-preference guidance reuse checks, reads/writes MongoDB, computes deterministic weighted aggregates, and publishes Redis scoring progress;
- scoring output is synthetic and deterministic per `(job_id, preference_key)` (`0..5`, `score_available=true`);
- queue payload shape and MongoDB persistence shape must remain unchanged.

Test mode must never change contract shape. It only replaces the model response source.

---

## 11. Failure Handling

Startup validation failures (fail-fast):
- missing `GEMINI_TOKEN` (and `GEMINI_API_KEY`) when `AI_SCORER_TEST_MODE!=1`;
- invalid `AI_SCORER_NA_THRESHOLD`, `GEMINI_DECISION_TIMEOUT_SECONDS`, `GEMINI_DECISION_MAX_RETRIES`, `AI_SCORER_MAX_DESCRIPTION_CHARS`, `AI_SCORER_MAX_PREFERENCES`, or `AI_SCORER_MAX_GUIDANCE_CHARS`.

The worker should log and skip (or record `scoring_status = skipped` when an identity is resolved), rather than crash the process, for recoverable message-level failures such as:
- malformed JSON;
- missing `user_id`, `job_id`, or `identity_id`;
- missing MongoDB job/company/identity linkage;
- no enabled identity preferences;
- empty job text (blank `title`, `location`, and `description`);
- closed job (`is_open = false`), which is skipped without a provider call.

Provider and API failures:
- Retry transient HTTP `429`, `5xx`, and network timeout errors with bounded exponential backoff up to `GEMINI_DECISION_MAX_RETRIES`.
- On non-retryable `4xx` responses, exhausted retries, or malformed/incomplete batch responses (any requested preference missing a valid `noul` or `score` answer), record `scoring_status = failed` on the `job-preference-scores` document, publish failure progress when appropriate, log structured diagnostics without exposing `GEMINI_TOKEN` or raw full job descriptions, and continue the main consumer loop.
- Gemini budget accounting uses shared Redis keys `coverletter:ai-scorer:gemini:daily:requests:<YYYYMMDD>` and `coverletter:ai-scorer:gemini:daily:tokens:<YYYYMMDD>` with TTLs to the next UTC day. Every HTTP attempt (including retries) atomically reserves one request against both request and recorded-token ceilings; successful response usage is added to the token counter. Redis guard failures fail closed by deferring requests.
- When the global request/token ceiling is reached, the main consumer pauses dequeueing with bounded backoff. If a budget denial happens mid-job (`GeminiBudgetExceeded`), the worker must not mark the score `failed` or overwrite existing preference scores; it leaves the score non-terminal/queued and requeues the canonical queue payload with `ZADD NX` so it can be retried after the daily budget resets. Budget denials are never retried as provider HTTP errors. In `AI_SCORER_TEST_MODE=1`, real budget blocking is bypassed.

Connection or infrastructure failures may temporarily abort processing, but the worker is expected to continue its main loop after retry delay.

---

## 12. Shared Protobuf Dependency

Shared data structures come from:
- `../../go/internal/proto/common/common.proto`

Relevant messages:
- `IdentityPreference`
- `JobDescription`
- `JobPreferenceScore`

Any shared persisted scoring-field change must be evaluated against both Python and Go consumers.

---

## 13. Editing Guardrails for Agents

Before changing this worker:
1. Read this file.
2. Check `../../go/cmd/api/SPEC.md` for producer-side queue contract.
3. Check `../web_crawler/SPEC.md` for scoring enqueue producer behavior.
4. Check `../../go/internal/proto/common/common.proto` before changing persisted scoring fields.
5. Preserve exact field names in Redis payloads and MongoDB documents.
6. If you change shared contracts, update Go API, crawler, scorer code, protobuf definitions, and related spec files in the same change set.
7. Keep the `0..5` scoring rubric in `scoring_prompt.py` and the offline canonical benchmark under `evals/decision_model/` aligned with Section 8 (including keeping `preference_key` excluded from model inputs).

Do not change these names without coordinated cross-service updates:
- `job_id`
- `preference_key`
- `score`
- `score_available`
- `preference_weight`
- `weighted_score`
- `scoring_status`

---

## 14. Source of Truth Hierarchy

Use these files in this order when working on the scoring worker:
1. this file for scorer-local behavior and contracts;
2. `../../go/cmd/api/SPEC.md` for API-produced queue contract;
3. `../web_crawler/SPEC.md` for crawler enqueue behavior;
4. `../../go/internal/proto/common/common.proto` for shared persisted structure;
5. `../../../spec.md` for broader product intent only.

If two files disagree on a shared contract, resolve the discrepancy explicitly in code and docs rather than guessing.
