# enrichment_heuristic_careers — Specification

**Authoritative reference for the `enrichment_heuristic_careers` package.**
Agents editing files in this folder MUST consult this file before making changes.

> Parent index: [`../SPEC.md`](../SPEC.md)
> Related specs: [`../enrichment_ats_enrichment/SPEC.md`](../enrichment_ats_enrichment/SPEC.md), [`../crawler_ats_job_extraction/SPEC.md`](../crawler_ats_job_extraction/SPEC.md), [`../dispatcher/SPEC.md`](../dispatcher/SPEC.md)
> Shared references: `../../go/internal/proto/common/common.proto`, `../../go/cmd/api/SPEC.md`, `../../../spec.md`

---

## 1. Purpose and Scope

The `enrichment_heuristic_careers` package is a decoupled fallback enrichment worker chained behind `enrichment_ats_enrichment` via a dedicated Redis queue.

When `enrichment_ats_enrichment` fails to find a supported ATS using static career paths (`/careers`, `/jobs`, `/work-with-us`, `/open-positions`, `/join-us`, `/company/careers`), it enqueues a `CompanyDiscoveryEvent` onto `enrichment_heuristic_careers_queue`. This worker consumes that event, performs a bounded best-first link crawl of the company's website guided by a lightweight, out-of-the-box local ONNX cross-encoder (no LLM / Gemini Decisions API calls and no model training required for v1), and:

1. **Supported ATS found (`greenhouse`, `lever`, `ashby`):** validates the resolved slug against the ATS API, writes `ats_provider`, `ats_slug`, and `heuristic_careers_enrichment` metadata to the company document, and dispatches a `WorkflowDispatchMessage` to `crawler_ats_job_extraction`.
2. **Non-ATS or unsupported-ATS careers page found:** persists the discovered `discovered_careers_url`, any detected unsupported ATS vendor hint, and whether `schema.org/JobPosting` JSON-LD was present, along with a retry cooldown (`next_retry_at`).
3. **Not found / JS-only shell:** records the outcome (`not_found` or `js_shell` with `needs_js_rendering=true`) and retry cooldown (`next_retry_at`) so downstream dispatchers stop repeatedly re-probing unresolvable domains.

### Explicitly Out of Scope (Phase 1)

- Extracting or normalizing unstructured job postings from arbitrary non-ATS HTML pages (deferred to Phase 2).
- Headless browser / Playwright JavaScript rendering (JS shells are detected and tagged via `needs_js_rendering` to measure prevalence before paying Raspberry Pi Swarm RAM costs).
- Paid LLM or Gemini Decisions API calls.
- Training or fine-tuning a custom cross-encoder (v1 uses a pre-trained MS MARCO cross-encoder out of the box).

---

## 2. Runtime and Entry Point

| Item | Value |
|---|---|
| Workflow module | `src.python.web_crawler.enrichment_heuristic_careers.workflow` |
| Worker module | `src.python.web_crawler.enrichment_heuristic_careers.worker` |
| Link extraction module | `src.python.web_crawler.enrichment_heuristic_careers.link_extractor` |
| Link scoring module | `src.python.web_crawler.enrichment_heuristic_careers.link_scorer` |
| Docker CMD | `python -m src.python.web_crawler.enrichment_heuristic_careers.worker --worker` |
| Input queue | `CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME` (default `enrichment_heuristic_careers_queue`) |
| Output queue | `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME` — one `WorkflowDispatchMessage` per company where a supported ATS is resolved |
| Progress channel | `CRAWLER_PROGRESS_CHANNEL_NAME` |
| Metrics endpoint | `METRICS_ADDR` (default `:9090`, `/metrics`, `/healthz`, `/readyz`) |
| Workflow ID | `enrichment_heuristic_careers` |

As an `enrichment_` workflow, `enrichment_heuristic_careers` runs asynchronously per company and is excluded from parent-run blocking (`coverletter:crawler:active_run:<run_id>:workflows`) and dashboard last-run crawler stats.

---

## 3. Environment Variables

Inherited from `CrawlerConfig`, plus heuristic-specific settings:

| Variable | Default | Purpose |
|---|---|---|
| `MONGO_HOST` | `mongodb://localhost:27017/` | MongoDB connection URI |
| `REDIS_HOST` | `localhost` | Standalone Redis host |
| `REDIS_PORT` | `6379` | Standalone Redis port |
| `REDIS_SENTINELS` | *(none)* | Comma-separated `host:port` list for Redis Sentinel failover mode |
| `REDIS_MASTER_NAME` | *(none)* | Sentinel master name (required when `REDIS_SENTINELS` is set) |
| `CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME` | `enrichment_heuristic_careers_queue` | Input queue consumed by this worker and written to by `enrichment_ats_enrichment` |
| `CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK` | `0` | Producer flag on `enrichment_ats_enrichment`: set `1` to enqueue `no_ats_provider` misses to this queue |
| `CRAWLER_HEURISTIC_CAREERS_QUEUE_MAX_DEPTH` | `1000` | Producer queue depth cap (`LLEN`) preventing unbounded Redis growth if this worker is paused or slow |
| `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME` | `crawler_ats_job_extraction_queue` | Output queue for `WorkflowDispatchMessage` when a supported ATS is resolved |
| `CRAWLER_PROGRESS_CHANNEL_NAME` | `crawler_progress_channel` | Redis pub/sub channel for progress snapshots |
| `HEURISTIC_MODEL_DIR` | `/app/models/heuristic_cross_encoder` | Local directory containing the bundled ONNX model and tokenizer files |
| `HEURISTIC_MODEL_NAME` | `cross-encoder/ms-marco-MiniLM-L-6-v2` | Logical identifier of the pre-trained cross-encoder model |
| `HEURISTIC_MAX_DEPTH` | `2` | Maximum link hop depth from the seed homepage |
| `HEURISTIC_MAX_PAGES_PER_COMPANY` | `6` | Hard cap on HTTP pages fetched per company |
| `HEURISTIC_MAX_CANDIDATES_PER_PAGE` | `50` | Maximum extracted links scored per page |
| `HEURISTIC_SCORE_THRESHOLD` | `0.0` | Minimum cross-encoder score required to enqueue a link into the crawl frontier (calibrated via offline eval) |
| `HEURISTIC_PER_COMPANY_TIMEOUT_SECONDS` | `25` | Wall-clock time budget per company crawl |
| `HEURISTIC_RETRY_COOLDOWN_DAYS` | `30` | Cooldown window before re-attempting companies where no supported ATS was found |
| `HEURISTIC_TEST_MODE` | `0` | If `1`, replace ONNX inference with a deterministic lexical scorer so tests run without model weights |
| `CRAWLER_HTTP_TIMEOUT_SECONDS` | `20` | HTTP read timeout per request |
| `CRAWLER_HTTP_CONNECT_TIMEOUT_SECONDS` | `5` | HTTP connect timeout per request |
| `CRAWLER_HTTP_MAX_REDIRECTS` | `5` | Maximum re-validated redirect hops |
| `CRAWLER_HTTP_MAX_RESPONSE_BYTES` | `5242880` | Maximum response body bytes buffered per request |
| `CRAWLER_BASE_DELAY_MS` | `1500` | Per-host politeness pacing delay between requests |
| `CRAWLER_USER_AGENT` | browser-like string | Request user-agent |

Rules:
- All outbound HTTP requests MUST go through `safe_http` (`safe_get`).
- This worker does **not** require `SERPER_API_KEY` or `GEMINI_TOKEN`.
- When `HEURISTIC_TEST_MODE=0`, missing or unreadable ONNX model artifacts in `HEURISTIC_MODEL_DIR` are a fail-fast startup error.

---

## 4. Responsibilities

The worker is responsible for:
- consuming `CompanyDiscoveryEvent` payloads from `CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME`;
- skipping companies that are already ATS-enriched, have a terminal failure, or are still inside their heuristic retry cooldown (`next_retry_at > now`);
- executing bounded best-first link discovery guided by a local ONNX cross-encoder;
- detecting supported ATS links/embeds (`<a href>`, `<iframe src>`, `<script src>`, inline JSON/HTML markers) and validating resolved slugs via `sources/ats_slug_resolver.validate_slug_via_api`;
- detecting unsupported ATS vendor hints, `schema.org/JobPosting` JSON-LD markers, and probable JS-only SPA shells;
- persisting results on `cover_letter_global.companies`;
- dispatching `WorkflowDispatchMessage` to `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME` when both `ats_provider` and `ats_slug` are resolved;
- publishing `running` → `completed` / `failed` progress snapshots per event.

The worker is **not** responsible for:
- scraping job descriptions from non-ATS career pages;
- scoring jobs against identity preferences;
- calling paid SERP (Serper) or LLM (Gemini) APIs;
- headless browser rendering.

---

## 5. Input & Output Contracts

### 5.1 Input Contract (from `enrichment_ats_enrichment`)

Producer contract:
- When `CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK=1` and `enrichment_ats_enrichment` finishes a company with `error_type == "no_ats_provider"`, it checks:
  1. the company is not currently inside `heuristic_careers_enrichment.next_retry_at > now`;
  2. `LLEN(CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME) < CRAWLER_HEURISTIC_CAREERS_QUEUE_MAX_DEPTH`.
- If both checks pass, it pushes a `CompanyDiscoveryEvent` serialized via `workflow_messages.company_discovery_event_to_json`:

```text
CompanyDiscoveryEvent {
  user_id:         string     // JWT sub (required)
  run_id:          string     // parent crawl run id
  workflow_run_id: string     // producer enrichment attempt id
  workflow_id:     "enrichment_ats_enrichment"
  identity_id:     string     // MongoDB identity _id hex (required)
  company_id:      string     // MongoDB company _id hex (required)
  reason:          "no_ats_provider"
  emitted_at:      Timestamp
}
```

### 5.2 Output Contract — ATS Extraction Dispatch

When a supported ATS provider and validated slug are resolved, push one `WorkflowDispatchMessage` to `CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME` (matching [`enrichment_ats_enrichment/SPEC.md`](../enrichment_ats_enrichment/SPEC.md) section 7):

```text
WorkflowDispatchMessage {
  user_id:          string
  run_id:           string
  workflow_run_id:  string  // new UUID hex
  workflow_id:      "crawler_ats_job_extraction"
  identity_id:      string
  company_id:       string
  ats_provider:     string  // "greenhouse" | "lever" | "ashby"
  ats_slug:         string
  trigger_kind:     "company_enriched"
  attempt:          1
  dispatched_at:    Timestamp
}
```

---

## 6. Cross-Encoder Link Scoring Model

### 6.1 Runtime & Pre-Trained Model Selection

Production runs on CPU-only Raspberry Pi Swarm nodes with tight RAM budgets (`docker/prod/README.md`). Therefore:
- Inference MUST run on **`onnxruntime` + `tokenizers`** (no PyTorch or `transformers` runtime dependency in the worker container).
- Model weights MUST be **INT8 quantized ONNX** and bundled into the container image at build time (zero network downloads at worker startup).
- **Zero training is required for v1.** Pre-trained MS MARCO passage-reranking cross-encoders are used out of the box:
  - **Default:** `cross-encoder/ms-marco-MiniLM-L-6-v2` (~22M params, ~23 MB INT8) — strong semantic recall on indirect phrasing (*"Come build with us"*, *"Life at Acme"*, *"Join the team"*).
  - **Ultra-light fallback:** `cross-encoder/ms-marco-TinyBERT-L-2-v2` (~4.4M params, ~5 MB INT8) — lower CPU latency/RAM if needed after benchmarking.

### 6.2 Query & Candidate Format

All extracted links from a fetched page are scored in a **single batched forward pass** (`max_length = 64` tokens):

- **Fixed query:**
  ```text
  company careers page open job positions hiring work with us
  ```
- **Candidate string per link:**
  ```text
  <anchor_text> | <title_or_aria_label> | <host_and_path> | <dom_region>
  ```
  where `dom_region` is one of `header`, `nav`, `footer`, `main`.

### 6.3 Test Mode

When `HEURISTIC_TEST_MODE=1`:
- the worker starts without ONNX model files or `onnxruntime` initialization;
- `link_scorer` uses a deterministic lexical heuristic scorer over the same candidate string;
- all queue, crawl, MongoDB, and progress contracts remain identical.

---

## 7. Heuristic Crawling Algorithm

### 7.1 Pre-Check & Seeding

1. Load company document from `cover_letter_global.companies` by `ObjectId(company_id)`.
2. Skip immediately if:
   - `ats_provider` and `ats_slug` are already set; or
   - `enrichment_ats_enrichment_terminal_failure` exists; or
   - `heuristic_careers_enrichment.next_retry_at` is present and in the future (`> utc_now`).
3. Build initial seed URLs (canonicalized and deduplicated) from `discovery_sources`:
   - `https://{normalized_domain}` (depth `0`, primary entry point)
   - `careers_url` and `source_url` if present and distinct.
4. If no valid seed URL exists, record `status = "not_found"` with cooldown and return.

### 7.2 Bounded Best-First Search

Maintain a visited URL set (canonicalized) and a max-heap priority queue keyed by `(effective_score, -depth, insertion_order)` where `effective_score = raw_score - depth_penalty * depth`.

Loop while the priority queue is non-empty, `pages_fetched < HEURISTIC_MAX_PAGES_PER_COMPANY`, and elapsed wall-clock time `< HEURISTIC_PER_COMPANY_TIMEOUT_SECONDS`:

1. **Pop & Fetch:** Pop the highest-priority unvisited URL. Fetch via `safe_http.safe_get` respecting `CRAWLER_BASE_DELAY_MS` between requests to the same host.
   - If the root domain fails with `dns_resolution` or `timeout`, record `enrichment_ats_enrichment_terminal_failure` and stop.
   - Non-HTML responses (`Content-Type` not HTML/XHTML) or `4xx`/`5xx` are skipped without terminating the search (unless root fails terminally).
2. **Immediate 0-ML Page Inspection:**
   - Check final redirected URL, `<a href>`, `<iframe src>`, `<script src>`, and raw HTML/inline JSON (`__NEXT_DATA__`, etc.) for supported ATS providers (`greenhouse`, `lever`, `ashby`) via shared helpers in `sources/ats_detector.py`.
   - If a supported ATS `board_url` is found and `resolve_direct_slug` validates against the provider API → **stop immediately** with `status = "ats_found"`.
   - Detect unsupported ATS vendor hosts/markers (e.g., `workable`, `personio`, `workday`, `bamboohr`, `recruitee`, `smartrecruiters`, `teamtailor`, `rippling`, `gem`, `breezy`, `jazzhr`, `notion`) and `<script type="application/ld+json">` entries with `@type: JobPosting`.
   - On depth `0` (root page): if `200 OK`, visible stripped text `< 200` characters, and `< 3` valid HTTP links extracted → mark `needs_js_rendering = true`.
   - Evaluate whether the current page (depth `>= 1`, or depth `0` with `JobPosting` JSON-LD) qualifies as a **non-ATS careers page candidate** (unsupported ATS detected, `JobPosting` JSON-LD present, or strong careers page title/H1 + incoming cross-encoder score). Retain the highest-confidence candidate seen so far.
3. **Link Extraction & Deterministic Pre-Filter** (only if `depth < HEURISTIC_MAX_DEPTH`):
   - Extract links from `<a href>` (resolved via `urljoin(response.url, href)`).
   - Drop non-`http(s)` schemes (`mailto:`, `tel:`, `javascript:`, `#anchors`), already-visited canonical URLs, static assets (`.pdf`, `.png`, `.jpg`, `.jpeg`, `.webp`, `.svg`, `.ico`, `.zip`, `.css`, `.js`, `.xml`, `.mp4`), and known non-careers noise paths (`/privacy`, `/terms`, `/legal`, `/cookie`, `/login`, `/signin`, `/signup`, `/register`, `/pricing`, `/blog`, `/press`, `/news`, `/docs`, `/status`, social profile domains).
   - **Domain policy:** Allow links on the same registrable domain (including subdomains such as `careers.acme.com`, `jobs.acme.com`, `apply.acme.com`), plus external links whose host matches a known ATS/careers platform or whose anchor text contains strong hiring intent (to catch hosted career portals).
   - Prioritize links located in `<header>`, `<nav>`, and `<footer>` ahead of `<main>`; cap to `HEURISTIC_MAX_CANDIDATES_PER_PAGE`.
4. **Cross-Encoder Batch Scoring:**
   - Score all filtered candidates on the page in one batched `link_scorer.score_batch(...)` call.
   - Push candidates with `score >= HEURISTIC_SCORE_THRESHOLD` into the frontier priority queue at `depth + 1`.

### 7.3 Terminal Outcome Selection

When the loop finishes without an early `ats_found` exit:
- If a qualifying non-ATS careers page was found → `status = "non_ats_careers_found"`.
- Else if `needs_js_rendering` was triggered on the root page → `status = "js_shell"`.
- Else → `status = "not_found"`.

---

## 8. MongoDB & Protobuf Contract

### 8.1 Company Document Fields Written (`cover_letter_global.companies`)

On `ats_found`, write both top-level ATS fields (matching `enrichment_ats_enrichment`) and the heuristic metadata subdocument:

```python
{
  "ats_provider": "greenhouse" | "lever" | "ashby",
  "ats_slug": "<validated-slug>",
  "heuristic_careers_enrichment": {
    "status": "ats_found",
    "discovered_careers_url": "<page or board URL where ATS was found>",
    "detected_vendor": "greenhouse" | "lever" | "ashby",
    "has_job_posting_jsonld": bool,
    "needs_js_rendering": False,
    "confidence_score": float,
    "pages_visited": int,
    "checked_at": datetime,        # UTC
    "next_retry_at": None,
  }
}
```

On non-ATS / miss outcomes (`non_ats_careers_found`, `js_shell`, `not_found`), do **not** write `ats_provider`/`ats_slug`; write:

```python
{
  "heuristic_careers_enrichment": {
    "status": "non_ats_careers_found" | "js_shell" | "not_found",
    "discovered_careers_url": "<best careers URL or empty string>",
    "detected_vendor": "<unsupported ATS vendor name or empty string>",
    "has_job_posting_jsonld": bool,
    "needs_js_rendering": bool,
    "confidence_score": float,
    "pages_visited": int,
    "checked_at": datetime,        # UTC
    "next_retry_at": datetime,     # checked_at + HEURISTIC_RETRY_COOLDOWN_DAYS
  }
}
```

On terminal root-domain DNS or timeout failure, write `enrichment_ats_enrichment_terminal_failure` using the exact schema defined in [`enrichment_ats_enrichment/SPEC.md`](../enrichment_ats_enrichment/SPEC.md) section 9.

### 8.2 Shared Protobuf (`common.proto`)

Add an optional `HeuristicCareersEnrichment heuristic_careers_enrichment = 12;` field to `message Company` in `src/go/internal/proto/common/common.proto` mirroring the fields above.

### 8.3 Dispatcher Cooldown Alignment

`dispatcher/main.py`'s `_query_companies_needing_enrichment` should exclude companies where `heuristic_careers_enrichment.next_retry_at > now` so companies that failed both static and heuristic discovery are not re-fanned out every 24h until their 30-day cooldown expires.

---

## 9. Failure Handling

| Scenario | Behaviour |
|---|---|
| Missing ONNX model at startup (`HEURISTIC_TEST_MODE=0`) | Fail fast on startup with clear error |
| Malformed `CompanyDiscoveryEvent` payload | Drop, log WARNING |
| Missing `user_id`, `identity_id`, or `company_id` | Drop, log WARNING |
| Company already has `ats_provider` + `ats_slug` | Skip silently (`skipped_count += 1`) |
| Company has terminal failure or `next_retry_at > now` | Skip silently (`skipped_count += 1`) |
| SSRF-blocked URL (`SSRFBlockedError`) | Skip URL/host, continue remaining frontier |
| Root domain DNS resolution or timeout failure | Record `enrichment_ats_enrichment_terminal_failure`, stop |
| Non-root page HTTP error / timeout | Skip page, continue remaining frontier within budget |
| Per-company timeout reached | Stop crawl loop, persist best outcome seen so far |
| ATS slug validation fails | Do not write `ats_provider`/`ats_slug`; treat as unresolved and continue frontier |
| Producer queue full (`>= CRAWLER_HEURISTIC_CAREERS_QUEUE_MAX_DEPTH`) | `enrichment_ats_enrichment` logs WARNING and skips fallback enqueue without failing |
| Redis connection loss | `redis_client = None`, sleep 2 s, reconnect |

---

## 10. Packaging, Deployment & Observability

- **Isolated dependencies:** `src/python/web_crawler/enrichment_heuristic_careers/requirements.txt` adds `onnxruntime`, `tokenizers`, and `numpy` exclusively for this worker image; other crawler images remain minimal.
- **Dedicated image:** `docker/x86_64/Dockerfile-enrichment-heuristic-careers` bakes the pre-exported INT8 ONNX model and tokenizer into `/app/models/heuristic_cross_encoder`.
- **Swarm deployment (`docker/prod/stack.yml`):**
  - Service `enrichment-heuristic-careers`: `replicas: 1`, `resources.limits.memory: 512M`, `resources.reservations.memory: 256M`, `METRICS_ADDR: ":9090"`.
  - Service `enrichment-ats-enrichment`: add `CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME: "enrichment_heuristic_careers_queue"` and `CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK: "1"`.
- **Observability:** Start `/metrics`, `/healthz`, `/readyz` on `METRICS_ADDR` via `start_worker_metrics`. Export:
  - input queue depth/age;
  - companies processed by outcome label (`ats_found`, `non_ats_careers_found`, `js_shell`, `not_found`, `terminal_failure`, `skipped`);
  - pages fetched per company;
  - ONNX batch inference latency;
  - current MongoDB vendor-hint counts as bounded gauges (`kind`, `vendor`, plus `vendor="other"`) and a total, refreshed with a short cache interval.

---

## 11. Offline Evaluation & Rollout Plan

Before enabling `CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK=1` in production:
1. Export `cross-encoder/ms-marco-MiniLM-L-6-v2` and `cross-encoder/ms-marco-TinyBERT-L-2-v2` to INT8 ONNX.
2. Run an offline dry-run benchmark against 50–100 real unenriched companies from MongoDB (`ats_provider` missing, no terminal failure).
3. Record and compare:
   - ATS recovery rate (`greenhouse` / `lever` / `ashby` found where static probing failed);
   - unsupported ATS vendor breakdown (to prioritize future ATS adapters);
   - `js_shell` rate (`needs_js_rendering`);
   - calibrated `HEURISTIC_SCORE_THRESHOLD`;
   - p50/p95 per-company latency and peak container RSS on CPU.

---

## 12. Editing Guardrails

- Do **not** add PyTorch, `transformers`, Playwright, or LLM/Gemini dependencies to this worker's runtime image.
- Do **not** add job-description scraping, role filtering, or AI scoring logic to this package.
- Keep ATS signature detection in `../sources/ats_detector.py` and slug validation in `../sources/ats_slug_resolver.py` so both `enrichment_ats_enrichment` and `enrichment_heuristic_careers` share one source of truth.
- All outbound HTTP requests MUST use `safe_http.safe_get`; never bypass SSRF, redirect, or response-size guards.
- Preserve `CompanyDiscoveryEvent` and `WorkflowDispatchMessage` protobuf boundaries (`workflow_messages.py`).
- Update `../SPEC.md`, `../enrichment_ats_enrichment/SPEC.md`, `../dispatcher/SPEC.md`, and `common.proto` together when wiring this workflow into production.
