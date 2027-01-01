# scheduler - Specification

**Authoritative reference for the scheduled crawl-trigger producer in the web crawler service set.**
Agents editing files in this folder MUST consult this file before making changes.

> Parent index: [`../SPEC.md`](../SPEC.md)
> Shared references: `../../../spec.md`, `../dispatcher/SPEC.md`, `../../../go/cmd/api/domains/crawls/SPEC.md`, `../../../go/cmd/api/domains/identities/SPEC.md`, `../../../go/cmd/api/domains/settings/SPEC.md`

---

## 1. Purpose and Scope

The `scheduler` package is a periodic trigger producer for identity-scoped crawl runs.
On each UTC cron tick, it evaluates enablement policies, scans eligible user identities, and enqueues deduplicated `CrawlTrigger` payloads onto `CRAWLER_TRIGGER_QUEUE_NAME`.

The scheduler does not execute crawl workflows directly and does not throttle downstream workflow execution itself. Global crawl concurrency (`CRAWLER_MAX_CONCURRENT_RUNS`) and workflow fan-out are owned by [`dispatcher`](../dispatcher/SPEC.md).

This specification covers:
- runtime modes, cron scheduling loop, and single-replica deployment;
- environment variables and Redis Sentinel support;
- three-tier enablement precedence (env kill-switch > global admin toggle > per-identity override);
- database enumeration and identity eligibility rules;
- deduplicated priority-ordered queue publication contract;
- live status and heartbeat publication to Redis for the Admin Settings view;
- failure, retry, and observability behavior.

This specification does not cover:
- crawler extraction or enrichment business logic;
- concurrency gating or workflow fan-out (owned by `dispatcher`);
- admin HTTP endpoints or frontend UI (owned by `api/domains/settings` and `coverletter-frontend`).

---

## 2. Runtime, Entry Point, and Deployment

| Item | Value |
|---|---|
| Module | `src.python.web_crawler.scheduler.main` |
| Docker image | Reuses `coverletter-web-crawler` image with overridden `command` |
| Docker CMD (worker) | `python -m src.python.web_crawler.scheduler.main --worker` |
| One-shot CLI (testing/ops) | `python -m src.python.web_crawler.scheduler.main --once` |
| Execution style | Long-lived UTC cron loop (`--worker`) or deterministic single-tick evaluation (`--once`) |
| Replicas | `1` (single-replica deployment in Docker Swarm) |
| Trigger cadence | 5-field UTC cron expression from `CRAWLER_SCHEDULER_CRON` (parsed with `croniter`) |
| Timezone | UTC only |
| Output queue | `CRAWLER_TRIGGER_QUEUE_NAME` (Redis Sorted Set + companion metadata hash) |
| Live status key | `CRAWLER_SCHEDULER_STATUS_KEY` (Redis string with TTL) |

### Scheduling Semantics

- **Cron parsing**: `CRAWLER_SCHEDULER_CRON` is validated at startup using `croniter` in UTC. An invalid expression is fatal and prevents startup.
- **Sleep-to-next-tick**: On startup in `--worker` mode, the scheduler computes the next UTC cron boundary strictly after `now` and waits in short interruptible intervals (bounded by `CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS`) so heartbeats stay fresh and `SIGINT`/`SIGTERM` triggers prompt graceful shutdown.
- **No catch-up on restart**: Missed ticks while the container was stopped are skipped; the scheduler waits for the next future cron boundary.
- **Double-fire guard**: After completing a tick for scheduled minute `T`, the next boundary is computed strictly after `max(T, now)` so a fast tick cannot fire twice in the same cron minute, and a slow tick that spans past the next boundary does not retroactively burst missed ticks.
- **`--once` mode**: Executes one evaluation tick immediately (still respecting the three-tier enablement rules), updates the Redis status key, and exits `0` on clean tick or non-zero on fatal/tick error.
- **Env kill-switch standby**: When `CRAWLER_SCHEDULER_ENABLED=0` in `--worker` mode, the process stays alive and continues refreshing its Redis heartbeat/status key with `env_enabled: false` (so Admin Settings clearly shows the scheduler is online and overridden by environment config), but never scans user databases or enqueues crawl triggers.

### High-Level Tick Loop

1. Load scheduler config and validate `CRAWLER_SCHEDULER_CRON` (fail fast if invalid).
2. Connect to MongoDB and Redis (standalone or Sentinel).
3. Publish initial live status/heartbeat to `CRAWLER_SCHEDULER_STATUS_KEY`.
4. Wait until next UTC cron tick (refreshing heartbeat every `CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS`).
5. On tick:
   - If `CRAWLER_SCHEDULER_ENABLED=0`, skip scan (`env_disabled`), refresh status, and continue.
   - Read global admin setting from `cover_letter_global.global_settings` (`_id: "crawler_scheduler"`). If `scheduled_crawl_enabled` is explicitly `false`, skip scan (`global_disabled`), update `last_tick_at` / `last_tick_summary`, and continue.
   - Mark status `running: true`, enumerate eligible user databases, scan identities in batches, apply eligibility checks, and enqueue deduplicated scheduled triggers.
   - Record tick summary counters, update `last_tick_at`, `next_tick_at`, `running: false`, and publish updated status to Redis.

---

## 3. Environment Variables

| Variable | Default | Required | Purpose |
|---|---|---|---|
| `CRAWLER_SCHEDULER_ENABLED` | `0` | No | Master kill-switch (`1`/`true` enables scheduling; `0`/`false` disables all scheduled triggers regardless of admin or identity settings) |
| `CRAWLER_SCHEDULER_CRON` | `0 */6 * * *` | No | 5-field UTC cron expression |
| `CRAWLER_SCHEDULER_SCAN_BATCH_SIZE` | `200` | No | MongoDB cursor `batch_size` when iterating identities per user database |
| `CRAWLER_SCHEDULER_DB_TIMEOUT_SECONDS` | `30` | No | MongoDB per-query timeout guardrail (`max_time_ms`) |
| `CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS` | `30` | No | Interval between Redis heartbeat/status refreshes (positive integer) |
| `CRAWLER_SCHEDULER_STATUS_KEY` | `coverletter:crawler:scheduler:status` | No | Redis key storing JSON scheduler status snapshot |
| `MONGO_HOST` | `mongodb://localhost:27017/` | Yes | MongoDB connection URI |
| `DB_NAME` | `cover_letter_global` | No | Global database name (used for `global_settings` and excluded from user DB scan) |
| `REDIS_HOST` | `localhost` | No | Standalone Redis host |
| `REDIS_PORT` | `6379` | No | Standalone Redis port |
| `REDIS_SENTINELS` | *(none)* | No | Comma-separated `host:port` list for Redis Sentinel failover mode |
| `REDIS_MASTER_NAME` | *(none)* | No | Sentinel master name (required when `REDIS_SENTINELS` is set) |
| `CRAWLER_TRIGGER_QUEUE_NAME` | `crawler_trigger_queue` | No | Redis Sorted Set key for deduplicated crawl-trigger payloads |
| `CRAWLER_TRIGGER_QUEUE_MAX_DEPTH` | `500` | No | Global trigger queue depth cap enforced atomically on scheduled enqueue |

Rules:
- Queue, channel, and status key names must remain env-driven and must not be hardcoded.
- Redis connections must use the shared `connect_redis(config)` helper (`redis_client.py`) so both standalone dev and Sentinel production stacks work identically.
- Cron expressions are interpreted in UTC only.
- Invalid cron config or non-positive batch/timeout/heartbeat values are fatal at startup.

---

## 4. Enablement Precedence and Identity Selection Rules

### 4.1 Three-Tier Enablement Precedence

Eligibility is resolved strictly in this order (highest priority first):

1. **Environment kill-switch (`CRAWLER_SCHEDULER_ENABLED`)**:
   - When `0` (default), scheduled crawling is unconditionally disabled. This overrides both Admin Settings and per-identity settings.
2. **Global admin toggle (`cover_letter_global.global_settings`)**:
   - Singleton document `_id: "crawler_scheduler"`, field `scheduled_crawl_enabled` (boolean).
   - If the document or field is absent, the global admin toggle defaults to `true`.
   - When `false`, scheduled crawling is disabled for all users and identities.
3. **Per-identity override (`identities.scheduled_crawl_enabled`)**:
   - Optional boolean field on `Identity` (defined as `optional bool scheduled_crawl_enabled` in `common.proto`).
   - If omitted/unset, defaults to `true` (eligible for scheduled crawling).
   - When explicitly `false`, that identity is skipped.

### 4.2 Database Enumeration

- Enumerate MongoDB databases matching prefix `cover_letter_`.
- Explicitly exclude:
  - `cover_letter_global`;
  - the configured `DB_NAME` (if different from `cover_letter_global`);
  - any database name equal to `cover_letter_` (empty suffix).
- Extract `user_id` by stripping the leading `cover_letter_` prefix (the suffix is the JWT `sub` claim).
- Sort database names deterministically before scanning.
- Iterate documents in each user database's `identities` collection using `batch_size(CRAWLER_SCHEDULER_SCAN_BATCH_SIZE)` and `max_time_ms(CRAWLER_SCHEDULER_DB_TIMEOUT_SECONDS * 1000)`.

### 4.3 Identity Eligibility Checks

For each identity document, evaluate in order:
1. **Valid identity**: `_id` must be present and serializable as a non-empty hex ObjectId string; otherwise skip (`invalid_identity`).
2. **Non-empty roles**: `roles` must be a non-empty list containing at least one non-whitespace role string (matching `POST /api/crawls` validation); otherwise skip (`no_roles`).
3. **Per-identity override**: if `scheduled_crawl_enabled` is explicitly `false`, skip (`disabled`).
4. **Already active check**: check shared Redis active-crawl state (`EXISTS coverletter:crawler:active_identity:<identity_id>`). If active, skip (`already_running`).
5. **Already queued check**: check membership in `CRAWLER_TRIGGER_QUEUE_NAME` (`ZSCORE` for canonical member `{"identity_id":"...","user_id":"..."}`). If already queued, skip (`already_queued`).
6. Otherwise, enqueue the scheduled crawl trigger only if the queue is below `CRAWLER_TRIGGER_QUEUE_MAX_DEPTH`; if saturated (`queue_full`), log/count `skipped_queue_full` and continue without error.

---

## 5. Deduplicated Queue Contract

Queue key: `CRAWLER_TRIGGER_QUEUE_NAME` (default `crawler_trigger_queue`, Redis **Sorted Set / `ZSET`**)
Companion metadata hash: `<CRAWLER_TRIGGER_QUEUE_NAME>:meta` (Redis **Hash**)

### Deduplication Key and Priority Score

- **ZSET member** (canonical dedup key, compact sorted-key JSON with no whitespace):
  ```json
  {"identity_id":"<identity hex object id>","user_id":"<jwt sub>"}
  ```
- **ZSET score** (priority-tiered Unix timestamp in milliseconds):
  - Manual API triggers (`POST /api/crawls`): `now_ms`
  - Scheduled triggers (`scheduler`): `1_000_000_000_000_000 + now_ms` (`SCHEDULED_SCORE_OFFSET_MS = 10^15`)
  - Both tiers fit with exact integer precision inside IEEE-754 double (`< 2^53`). Lower scores are popped first by `dispatcher`, so manual triggers always jump ahead of queued scheduled triggers while FIFO ordering is preserved within each tier.

### Companion Metadata Payload

Stored in `<CRAWLER_TRIGGER_QUEUE_NAME>:meta` under field = canonical ZSET member string, using the canonical `CrawlTriggerQueuePayload` contract:

```json
{
  "user_id": "<jwt sub>",
  "run_id": "<scheduler-generated hex run id>",
  "identity_id": "<identity hex object id>",
  "requested_at": { "seconds": 1711234567, "nanos": 0 },
  "trigger_source": "scheduled"
}
```

### Atomic Enqueue Semantics

- Enqueue uses an atomic Redis Lua script (`ZADD <queue> NX <score> <member>` + `HSET <queue>:meta <member> <payload_json>` only when `ZADD` adds a new member).
- If the member is already present in `CRAWLER_TRIGGER_QUEUE_NAME`, the Lua script returns `0` without overwriting the existing score or metadata (preserving any higher-priority manual trigger or earlier scheduled trigger), and the scheduler records skip reason `already_queued`.
- `user_id`, `run_id`, and `identity_id` are required and non-empty.
- Scheduler must construct `CrawlTriggerQueuePayload` via generated protobuf classes (`common_pb2.CrawlTriggerQueuePayload`) and serialize using shared helpers in `workflow_messages.py`.
- Scheduler must never publish user-controlled database names; workers derive per-user DB from `user_id`.
- Scheduler enqueues all eligible identities found during the tick; `dispatcher` consumes the queue one by one up to `CRAWLER_MAX_CONCURRENT_RUNS` (default `1`).

---

## 6. Live Status and Heartbeat Contract (Redis)

To let the Admin Settings API and UI display real-time scheduler state without duplicating scheduler env vars onto the API container, the scheduler writes a JSON snapshot to `CRAWLER_SCHEDULER_STATUS_KEY` (default `coverletter:crawler:scheduler:status`) with a TTL of `3 * CRAWLER_SCHEDULER_HEARTBEAT_INTERVAL_SECONDS` (default `90` seconds).

Status payload shape:

```json
{
  "env_enabled": true,
  "admin_enabled": true,
  "effective_enabled": true,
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
  }
}
```

Rules:
- `admin_enabled` reflects the latest read of `cover_letter_global.global_settings` (`_id: "crawler_scheduler"`, defaulting to `true` when absent).
- `effective_enabled` is `env_enabled and admin_enabled`.
- `last_tick_summary.status` is one of `"completed"`, `"skipped_env_disabled"`, `"skipped_global_disabled"`, or `"failed"`.
- `last_tick_at` and `last_tick_summary` are `null` until the first tick executes in the current process lifetime.
- Heartbeat writes are best-effort: a transient Redis write error logs a warning and retries on the next heartbeat interval without crashing the scheduler loop.

---

## 7. Failure Handling and Observability

| Scenario | Behavior |
|---|---|
| Invalid cron expression or invalid numeric config | Fail fast at startup with error log and non-zero exit |
| `CRAWLER_SCHEDULER_ENABLED=0` | Stay alive (in `--worker`), publish heartbeat with `env_enabled: false`, skip all ticks |
| Admin setting `scheduled_crawl_enabled=false` | Skip tick, record `skipped_global_disabled`, log info |
| Mongo read error for `global_settings` | Log warning, abort current tick without enqueueing (fail closed), retry on next tick |
| Mongo read error for one user DB | Log warning, increment `errors`, continue with next DB |
| Redis enqueue failure for one identity | Retry with bounded exponential backoff; if still failing, log warning, increment `errors`, continue with next identity |
| Redis connection loss between ticks | Reconnect via `connect_redis(config)` on next heartbeat/tick |
| Identity already running or already queued | Skip enqueue and log info/warning with skip reason |
| Identity missing `_id` or empty `roles` | Skip identity and log warning |

Observability expectations:
- Log startup configuration (excluding credentials), resolved UTC cron, and first `next_tick_at`.
- Log cron tick start and completion with full summary counts.
- Log each enqueue decision with `user_id`, `identity_id`, and `run_id`.
- Log skip reason categories (`env_disabled`, `global_disabled`, `disabled`, `no_roles`, `already_running`, `already_queued`, `invalid_identity`).

---

## 8. Editing Guardrails

- Do not add crawler extraction or workflow execution logic to `scheduler`.
- Do not bypass `CRAWLER_TRIGGER_QUEUE_NAME` with direct workflow queue dispatch.
- Do not duplicate concurrency gating in `scheduler`; `dispatcher` owns `CRAWLER_MAX_CONCURRENT_RUNS`.
- Always exclude `cover_letter_global` (and configured `DB_NAME`) when enumerating `cover_letter_*` databases.
- Keep `CRAWLER_SCHEDULER_ENABLED=0` as an unconditional kill-switch overriding Admin Settings and per-identity settings.
- Keep queue payload, dedup ZSET member, priority scoring, and active-run Redis keys aligned with `dispatcher/SPEC.md` and `api/domains/crawls/SPEC.md`.
- Keep Redis status payload aligned with `api/domains/settings/SPEC.md`.
