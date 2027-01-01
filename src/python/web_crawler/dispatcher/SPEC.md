# dispatcher — Specification

**Authoritative reference for the `dispatcher` package.**
Agents editing files in this folder MUST consult this file before making changes.

> Parent index: [`../SPEC.md`](../SPEC.md)
> Shared references: [`../scheduler/SPEC.md`](../scheduler/SPEC.md), `../../go/cmd/api/SPEC.md`, `../../go/cmd/api/domains/crawls/SPEC.md`, `../../../spec.md`

---

## 1. Purpose and Scope

The `dispatcher` package is the single crawl-admission and fan-out worker for the web-crawler system.
It consumes deduplicated, priority-ordered crawl-trigger requests from `CRAWLER_TRIGGER_QUEUE_NAME`, enforces global crawl concurrency (`CRAWLER_MAX_CONCURRENT_RUNS`) and one-active-crawl-per-identity protection using shared Redis state, bootstraps progress state, and fans out `WorkflowDispatchMessage` messages to every parallel crawler workflow queue.

Trigger payloads can be produced by manual API calls (`POST /api/crawls`) and by the [`scheduler`](../scheduler/SPEC.md) service. Manual triggers carry higher priority in the queue so interactive user crawls run ahead of queued scheduled crawls.

The dispatcher has **no knowledge of business extraction logic**. It does not load identities and does not inspect extraction payload content. It may host shared queue-enqueue helpers reused by other workers.

---

## 2. Runtime and Entry Point

| Item | Value |
|---|---|
| Module | `src.python.web_crawler.dispatcher.main` |
| Docker CMD | `python -m src.python.web_crawler.dispatcher.main --worker` |
| Execution style | Long-lived Redis queue worker (`--worker` flag required) |
| Input queue | `CRAWLER_TRIGGER_QUEUE_NAME` (default `crawler_trigger_queue`, Redis Sorted Set + `<queue>:meta` hash) |
| Active-run state | Shared Redis keys (`coverletter:crawler:active_*`) |
| Output queues | `CRAWLER_YCOMBINATOR_QUEUE_NAME`, `CRAWLER_HACKERNEWS_QUEUE_NAME`, `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME`, `CRAWLER_LEVELSFYI_QUEUE_NAME`, `CRAWLER_4DAYWEEK_QUEUE_NAME`, `CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME` |
| Progress channel | `CRAWLER_PROGRESS_CHANNEL_NAME` (publishes initial `queued` snapshot or terminal `rejected` snapshot) |

---

## 3. Environment Variables

Inherited from `CrawlerConfig`. Relevant subset:

| Variable | Default | Purpose |
|---|---|---|
| `MONGO_HOST` | `mongodb://localhost:27017/` | MongoDB URI for company fan-out query |
| `REDIS_HOST` | `localhost` | Standalone Redis connection host |
| `REDIS_PORT` | `6379` | Standalone Redis connection port |
| `REDIS_SENTINELS` | *(none)* | Comma-separated `host:port` list for Redis Sentinel failover mode |
| `REDIS_MASTER_NAME` | *(none)* | Sentinel master name (required when `REDIS_SENTINELS` is set) |
| `CRAWLER_TRIGGER_QUEUE_NAME` | `crawler_trigger_queue` | Deduplicated Sorted Set queue this worker consumes |
| `CRAWLER_MAX_CONCURRENT_RUNS` | `1` | Maximum active parent crawl runs allowed globally across all identities |
| `CRAWLER_ACTIVE_RUN_TTL_SECONDS` | `7200` | Safety TTL on Redis active-run tracking keys to prevent deadlock if a worker crashes |
| `CRAWLER_COMPLETION_COOLDOWN_SECONDS` | `1800` | Per-identity cooldown TTL written when the final crawler workflow of a run completes |
| `CRAWLER_TRIGGER_QUEUE_MAX_DEPTH` | `500` | Maximum trigger queue depth accepted by producers |
| `CRAWLER_ENRICHMENT_FANOUT_COOLDOWN_SECONDS` | `86400` | Per-company deduplication/cooldown TTL for dispatcher enrichment fan-out |
| `CRAWLER_ENRICHMENT_FANOUT_MAX_PER_TRIGGER` | `100` | Maximum enrichment events emitted per processed crawl trigger |
| `CRAWLER_YCOMBINATOR_QUEUE_NAME` | `crawler_ycombinator_queue` | Fan-out target |
| `CRAWLER_HACKERNEWS_QUEUE_NAME` | `crawler_hackernews_queue` | Fan-out target |
| `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME` | `crawler_ats_job_extraction_queue` | Fan-out target |
| `CRAWLER_LEVELSFYI_QUEUE_NAME` | `crawler_levelsfyi_queue` | Fan-out target |
| `CRAWLER_4DAYWEEK_QUEUE_NAME` | `crawler_4dayweek_queue` | Fan-out target |
| `CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME` | `enrichment_ats_enrichment_queue` | Enrichment fan-out target |
| `CRAWLER_PROGRESS_CHANNEL_NAME` | `crawler_progress_channel` | Progress publication channel |
| `JOB_SCORING_QUEUE_NAME` | `job_scoring_queue` | Redis sorted set used by shared `enqueue_scoring_if_needed` helper |

---

## 4. Responsibilities

- Enforce `CRAWLER_MAX_CONCURRENT_RUNS` before popping the next trigger from `CRAWLER_TRIGGER_QUEUE_NAME`:
  - Prune stale entries from `coverletter:crawler:active_runs` whose per-run workflow set or identity lock has expired.
  - While active run count `>= CRAWLER_MAX_CONCURRENT_RUNS`, wait briefly (e.g., 2s) and re-check without popping from the queue so pending triggers remain visible and deduplicated in `CRAWLER_TRIGGER_QUEUE_NAME`.
- Atomically pop the lowest-score entry from `CRAWLER_TRIGGER_QUEUE_NAME` together with its payload from `<CRAWLER_TRIGGER_QUEUE_NAME>:meta` using a Redis Lua script (manual triggers pop ahead of scheduled triggers; FIFO within each priority tier).
- Validate that `user_id`, `run_id`, and `identity_id` are all non-empty; drop malformed messages with a warning log.
- Enforce one-active-crawl-per-identity via shared Redis active-run state:
  - Atomically claim `coverletter:crawler:active_identity:<identity_id>` (`SET ... NX EX <ttl>`).
  - If already claimed by another active run, do **not** fan out workflows; publish a terminal `CrawlProgress` snapshot with `status = "rejected"` and `reason = "already_running"`.
- Register the accepted parent run in Redis (`coverletter:crawler:active_runs` and `coverletter:crawler:active_run:<run_id>:workflows` containing all dispatched `crawler_` `workflow_run_id`s) before/as workflows are dispatched.
- Publish a single `queued` progress snapshot before dispatching any workflows.
- Generate one `workflow_run_id` per downstream workflow and push one `WorkflowDispatchMessage` per target crawler queue (`crawler_ycombinator`, `crawler_hackernews`, `crawler_ats_job_extraction`, `crawler_levelsfyi`, `crawler_4dayweek`).
- Query MongoDB `companies` collection for companies that need ATS enrichment (no terminal failure, and `ats_provider` or `ats_slug` missing/null) and push at most `CRAWLER_ENRICHMENT_FANOUT_MAX_PER_TRIGGER` `CompanyDiscoveryEvent(reason="no_ats_slug")` messages to `CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME`. Before pushing each event, atomically claim the per-company TTL key `coverletter:crawler:enrichment-fanout:<company_id>` (`SET NX EX CRAWLER_ENRICHMENT_FANOUT_COOLDOWN_SECONDS`); skip companies already in cooldown, release the claim if enqueueing fails, and skip fan-out when Redis deduplication is unavailable.
- Provide the shared `enqueue_scoring_if_needed` helper used by other workers to enqueue `job_scoring_queue` messages only when `(job_id, identity_id)` has no terminal score (`failed`/`skipped` are re-queueable). The helper enqueues canonical sorted-key JSON into the Redis sorted set with `ZADD NX` and the enqueue timestamp in Unix milliseconds; if an identical message is already waiting, it logs DEBUG and does not add a duplicate.
- Log each dispatched workflow with `user_id`, `run_id`, `workflow_run_id`, and `identity_id`.
- Reconnect to Redis automatically on connection loss and retry after a brief sleep.

**Not responsible for:**
- Loading or validating identity documents from MongoDB.
- Evaluating cron schedules or enablement policies (owned by `scheduler`).
- Any crawl, enrichment, or scoring execution logic.

---

## 5. Input Contract and Shared Active-Run State

### 5.1 Deduplicated Priority Queue (`CRAWLER_TRIGGER_QUEUE_NAME`)

- **Sorted set key**: `CRAWLER_TRIGGER_QUEUE_NAME` (default `crawler_trigger_queue`)
  - Member: canonical compact sorted-key JSON `{"identity_id":"<hex>","user_id":"<jwt sub>"}`
  - Score: `now_ms` for manual triggers; `1_000_000_000_000_000 + now_ms` for scheduled triggers
- **Metadata hash key**: `<CRAWLER_TRIGGER_QUEUE_NAME>:meta`
  - Field: canonical member string
  - Value: JSON serialized `CrawlTriggerQueuePayload`:

```
CrawlTriggerQueuePayload {
  user_id:        non-empty string   // JWT sub
  run_id:         non-empty string   // parent run identifier
  identity_id:    non-empty string   // MongoDB identity _id (hex)
  requested_at:   Timestamp
  trigger_source: optional string    // "manual" | "scheduled"
}
```

Popping uses a single atomic Lua script (`ZPOPMIN` + `HGET` + `HDEL`) so the metadata entry is always removed with its sorted-set member. Parsed via `parse_crawl_trigger` from `workflow_messages.py`. Invalid JSON or missing required fields causes the message to be dropped with a `WARNING` log.

### 5.2 Shared Redis Active-Crawl State

Tracked in Redis so `api`, `scheduler`, `dispatcher`, and worker `progress.py` share one authoritative view of active crawls across processes and restarts:

| Redis Key | Type | TTL | Purpose |
|---|---|---|---|
| `coverletter:crawler:active_runs` | Hash (`run_id -> JSON`) | None (pruned on stale/completion) | Registry of currently active parent crawl runs (`run_id`, `identity_id`, `user_id`, `started_at`, `updated_at`) |
| `coverletter:crawler:active_identity:<identity_id>` | String (`run_id`) | `CRAWLER_ACTIVE_RUN_TTL_SECONDS` | Per-identity active-run lock/pointer preventing concurrent crawls for the same identity |
| `coverletter:crawler:active_run:<run_id>:workflows` | Set (`workflow_run_id`) | `CRAWLER_ACTIVE_RUN_TTL_SECONDS` | Blocking `crawler_` workflow attempts still in flight for `run_id` |
| `coverletter:crawler:cooldown:<identity_id>` | String (`1`) | `CRAWLER_COMPLETION_COOLDOWN_SECONDS` | Post-completion identity cooldown checked by manual crawl triggers |
| `coverletter:crawler:enrichment-fanout:<company_id>` | String (`1`) | `CRAWLER_ENRICHMENT_FANOUT_COOLDOWN_SECONDS` | Deduplication/cooldown key for dispatcher enrichment fan-out |

Lifecycle rules:
- Only `crawler_` workflows count toward blocking scope; `enrichment_` workflows are excluded (matching `api/domains/crawls/SPEC.md`).
- `dispatcher` registers all 5 dispatched `crawler_` `workflow_run_id`s in `coverletter:crawler:active_run:<run_id>:workflows` with `CRAWLER_ACTIVE_RUN_TTL_SECONDS`, sets `coverletter:crawler:active_identity:<identity_id>`, and writes `run_id` into `coverletter:crawler:active_runs`.
- When any `crawler_` worker publishes progress via `progress.py`:
  - `running`: refreshes the TTL on `active_identity:<identity_id>` and `active_run:<run_id>:workflows` (heartbeat) and updates `updated_at` in `active_runs`.
  - Terminal (`completed`, `failed`, `rejected`): removes `workflow_run_id` from `active_run:<run_id>:workflows`. When the set becomes empty (`SCARD == 0`), atomically deletes `active_run:<run_id>:workflows`, deletes `active_identity:<identity_id>` (if its value matches `run_id`), and removes `run_id` from `active_runs`.
- Stale-run pruning: before checking concurrency capacity, `dispatcher` checks each `run_id` in `active_runs`; if `active_run:<run_id>:workflows` no longer exists (expired or empty) or `active_identity:<identity_id>` has expired, `dispatcher` removes the stale entry from `active_runs` and releases the slot.

---

## 6. Output Contracts

### 6.1 WorkflowDispatchMessage

One message per target crawler workflow pushed to each queue:

```
WorkflowDispatchMessage {
  user_id:          string  // forwarded from trigger
  run_id:           string  // forwarded from trigger
  workflow_run_id:  string  // new UUID hex per workflow
  workflow_id:      string  // e.g. "crawler_ycombinator"
  identity_id:      string  // forwarded from trigger
  trigger_kind:     "public_crawl"
  attempt:          1
  dispatched_at:    Timestamp
}
```

### 6.2 CompanyDiscoveryEvent

One message per unenriched company pushed to `CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME`:

```
CompanyDiscoveryEvent {
  user_id:          string  // forwarded from trigger
  run_id:           string  // forwarded from trigger
  workflow_run_id:  string  // single UUID hex shared across all enrichment fan-out events for this trigger
  workflow_id:      "dispatcher"
  identity_id:      string  // forwarded from trigger
  company_id:       string  // MongoDB _id hex
  reason:           "no_ats_slug"
  emitted_at:       Timestamp
}
```

Selection criteria: companies collection documents where `enrichment_ats_enrichment_terminal_failure` does not exist, (`ats_provider` is missing/null **or** `ats_slug` is missing/null), and `heuristic_careers_enrichment.next_retry_at` is absent/null or not in the future.

---

## 7. Failure Handling

| Scenario | Behaviour |
|---|---|
| Malformed trigger payload | Drop message, log WARNING, continue |
| Missing `user_id`, `run_id`, or `identity_id` | Drop message, log WARNING, continue |
| Identity already has an active run | Do not dispatch; publish terminal progress `status="rejected"`, `reason="already_running"` |
| Active runs `>= CRAWLER_MAX_CONCURRENT_RUNS` | Do not pop from trigger queue; sleep briefly and re-check |
| Worker crash before publishing terminal progress | Safety TTL (`CRAWLER_ACTIVE_RUN_TTL_SECONDS`) expires stale active-run keys so the slot self-heals |
| Redis connection loss | Set `redis_client = None`, sleep 2 s, reconnect on next iteration |
| Fan-out push failure mid-dispatch | Clean up un-dispatched workflow IDs (or release active-run lock if zero workflows dispatched), log error, reconnect |

---

## 8. Editing Guardrails

- Do **not** add workflow-specific business logic here.
- MongoDB access is limited to the `companies` collection for enrichment fan-out (and `job-preference-scores` inside the shared `enqueue_scoring_if_needed` helper); no other collections may be queried in this module.
- New parallel `crawler_` workflows must be added as additional `_dispatch_workflow` calls, registered in `coverletter:crawler:active_run:<run_id>:workflows`, and documented in this SPEC.
- Keep `CRAWLER_TRIGGER_QUEUE_NAME` ZSET + `:meta` contract and `coverletter:crawler:active_*` keys aligned with `scheduler/SPEC.md`, `web_crawler/SPEC.md`, and `api/domains/crawls/SPEC.md`.
- The `trigger_kind` field must remain `"public_crawl"` for dispatcher-originated `WorkflowDispatchMessage` messages.
