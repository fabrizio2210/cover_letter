# The Curator

This is a web application which allows multiple users to discover job opportunities and evaluate them before applying.
The idea is to discover relevant openings and rank them against user preferences by leveraging LLM services (the Gemini Decisions API for job scoring).

This document describes product and architecture intent at a high level.
Implementation contracts are defined in:
- [Backend API Specification](src/go/cmd/api/SPEC.md)
- [Frontend Specification](src/js/coverletter-frontend/src/app/SPEC.md)
- [AI Scorer Specification](src/python/ai_scorer/SPEC.md)
- [Web Crawler Specification](src/python/web_crawler/SPEC.md)
- [SMTP Emailer Specification](src/go/cmd/emailer/SPEC.md)
- [Job Alert Alerter Specification](src/go/cmd/alerter/SPEC.md)
- [Observability Specification](docs/observability/SPEC.md)

## Structure of the application

It will be the usual 3 tier architecture on Docker, deployed on an on-premise infrastructure composed of Raspberry Pis (ARM) running Docker Swarm. Traefik is used as a reverse proxy to handle traffic and provide TLS certificates.

The stack consists of:
- a frontend in Angular served from one or multiple Docker containers.
- a backend in Golang exposing HTTP API with GinTonic, served from one or multiple Docker containers.
- batch workers in Python and Golang to asynchronously process data, in Docker containers.
- a MongoDB database to store the data, still in containerized form.
- a Redis instance to queue crawler-trigger jobs, job-scoring jobs, crawler progress events, emails, and temporary codes.

### Workflow

#### Scraping job descriptions and company info

The primary acquisition flow is job discovery. An async crawler collects openings from supported discovery sources, normalizes jobs into a shared internal shape, and persists discovered job descriptions first, together with source metadata and company linkage.

The Job Discovery tab can trigger a crawl for an arbitrary selected identity. The frontend sends the trigger to the Go API, the API enqueues a crawl request on Redis, and the `web_crawler` worker consumes that request asynchronously.

In addition to manual triggers, a dedicated single-replica `scheduler` worker enqueues crawl requests automatically on a UTC cron schedule (`CRAWLER_SCHEDULER_CRON`). On each tick, it scans eligible identities across user databases (excluding `cover_letter_global`), validates non-empty `roles`, checks shared Redis active-run state, and pushes deduplicated scheduled triggers to `crawler_trigger_queue`.

Scheduled crawl enablement follows three-tier precedence (highest to lowest):
1. `CRAWLER_SCHEDULER_ENABLED=0` environment kill-switch unconditionally disables scheduled crawling and overrides admin and per-identity settings (while still publishing live scheduler status/heartbeat to Redis).
2. Global Admin Settings toggle (`scheduled_crawl_enabled` in `cover_letter_global.global_settings`, managed at `/admin/settings` alongside live scheduler status) disables scheduled crawling globally when `false` (defaults to `true` when absent).
3. Optional per-identity `scheduled_crawl_enabled` override on `Identity` defaults to `true` when omitted and opts that identity out when `false`.

Each crawl execution is scoped by an explicit `identity_id`. Runs without `identity_id` are invalid.

`crawler_trigger_queue` is a deduplicated, priority-ordered Redis sorted set (`ZSET`) paired with a metadata hash: at most one pending trigger exists per `(user_id, identity_id)`, and manual `POST /api/crawls` triggers jump ahead of queued scheduled triggers. The `dispatcher` consumes triggers one by one up to the global concurrency cap (`CRAWLER_MAX_CONCURRENT_RUNS`, default `1`) and enforces one active crawl per identity using shared Redis active-run tracking. A second trigger for an already-active identity is rejected (or skipped by the scheduler) until the active crawl reaches a terminal state.

Crawler internals, including discovery inputs, source adapters, and workflow design, are intentionally specified only in [Web Crawler Specification](src/python/web_crawler/SPEC.md).

At this product level, the crawler behavior is defined as an asynchronous, identity-scoped process that persists partial and final results to MongoDB during execution.

While a crawl is running, the crawler emits progress updates via Redis. The backend relays the latest crawl progress to the frontend so it can be shown live on both the Dashboard and Job Discovery views.

The scoring worker also emits independent progress updates through Redis while AI scoring is processing queued jobs. Scoring progress is a separate process lifecycle and starts at `0%` for each scoring run. In shared UI widgets that can show either crawl or scoring progress, crawl progress has precedence whenever both streams are active for the same identity.

If a scraped job references a company not yet present in the database, the system should create the company automatically and link the job description to it. This keeps the discovery pipeline autonomous while preserving the company-centric data model already used by the application.

The crawler may still coexist with manual data entry for companies, but job-description discovery becomes the primary way to identify opportunities.

#### Score and filter job descriptions

After job descriptions are stored, the system asynchronously evaluates them against weighted user preferences defined on the selected identity profile. Preferences can represent requirements such as remote work, heavy coding, or sector fit. The AI does not decide the final ranking directly: for each preference it returns only a score from 0 to 5, while the overall score is computed deterministically by the application using the stored weights.

Score visualization contract:
- the Job Discovery UI must display the deterministic `weighted_score` as the primary ranking value;
- the Job Discovery UI must also display embedded `preference_scores` entries so users can inspect each preference-level score (`score` or N/A) together with its `preference_key` and `preference_guidance` context.

Per-preference scoring lifecycle:
- each stored per-preference result keeps the scored `preference_guidance` snapshot and is reusable only while that guidance remains unchanged for the same `preference_key`;
- when `preference_guidance` changes, only the affected preference score is recomputed, while unchanged preferences remain reusable;
- `weighted_score` is recomputed and persisted whenever `preference_guidance` or `preference_weight` changes;
- when a preference is removed from an identity, matching embedded entries are removed from `preference_scores` in `job-preference-scores` by `preference_key`, then `weighted_score` is recomputed.

Top-ranked job list:
- the per-user `top-job-lists` collection stores one materialized ordered list of up to `TOP_JOBS_LIMIT` (default `100`) open, scored, score-available jobs per identity, including job/company and score snapshots;
- the default ranked Job Discovery feed is served from this list with embedded scores instead of scanning job descriptions and scores; filtered/search/other-sort queries keep the full query path but include embedded score fields;
- single-job scoring updates only the affected entry incrementally (full rebuild only for missing/legacy/empty lists, preference updates, and backfill); job close/delete removes entries directly;
- an idempotent backfill (`make backfill-top-job-lists` / `scripts/backfill_top_job_lists.py`) populates or migrates lists for existing score data.

Job alerts:
- users can save the active Job Discovery filter as a daily or weekly alert from `/dashboard/job-discovery`;
- alerts deliver to the user's verified email through the shared Redis email queue and SMTP emailer;
- each alert keeps a per-user snapshot of tracked jobs; scheduled evaluation sends a digest for newly matching open jobs and previously tracked jobs that closed or were deleted, without reporting the same retirement twice;
- alert evaluation runs in the dedicated single-replica Go `alerter` worker while the API owns CRUD and immediate snapshot seeding;
- the alerter can proactively enqueue deduplicated retirement checks on `enrichment_retiring_jobs_queue`.

Separation of concerns:
- `roles` define discovery scope for crawler queries.
- `preferences` define scoring criteria and weights.

ATS extraction guardrail:
- if an identity has an empty `roles` list, `crawler_ats_job_extraction` emits no jobs for that execution.

The preferred architecture is to store all job descriptions first and score them afterward. This separates scraping from AI latency, preserves raw data for later re-scoring, and allows the user to change preferences without having to crawl the sources again.

If a job cannot resolve required scoring prerequisites (for example a missing or invalid `identity_id`, or an identity with no enabled preferences), scoring is skipped for that job rather than failing the full crawl.

Re-crawled jobs are always re-enqueued for scoring when scoring enqueue is enabled.

The scoring flow is handled by a dedicated `ai_scorer` worker service. `ai_scorer` consumes job-scoring queue messages and evaluates job/preference fit via the Gemini Decisions API (`gemini-decision-2` by default), sending each job's normalized title, location, and description once per request with all stale or missing enabled preferences batched as structured decision questions. `ai_scorer` authenticates using the `COVERLETTER_GEMINI_TOKEN` secret (`GEMINI_TOKEN`) and bounds concurrent job executions through `AI_SCORER_PARALLELISM`. No local Ollama service or embedding model is required in the stack.

When crawl progress or scoring progress reaches a terminal state, the Job Discovery view refreshes the job list automatically so newly discovered jobs and updated scoring fields are visible without a manual page reload.

## Observability

Application-level observability is standardized in [Observability Specification](docs/observability/SPEC.md):

- every long-running service exposes internal Prometheus-format `/metrics` plus `/healthz` and HTTP services expose `/readyz` on the private overlay network;
- metrics and structured logs follow low-cardinality/no-PII rules and include service, workflow, queue, and failure-outcome telemetry;
- a single-replica Zabbix Agent 2 service in the production stack uses active checks to scrape application metrics outbound to the existing Zabbix server;
- the Zabbix server address is supplied via the `COVERLETTER_ZBX_SERVER_ACTIVE` Swarm secret, while the internal agent hostname is plain configuration;
- the existing Admin Settings crawler telemetry remains an operator UI; Zabbix uses the machine-readable metrics contract for alerting and dashboards.

## Structure of the data

The persistence model is split between one global database and one database per user.

Global database (fixed name): `cover_letter_global`
- `job-descriptions`
- `companies`
- `global_settings`
- `stats`

Per-user database (name: `cover_letter_<sub>`, where `sub` is the user UUID from JWT):
- `identities`
- `job-preference-scores`
- `top-job-lists`
- `user_settings`
- `crawls`
- `job_alerts`
- `job_alert_snapshots`

Exact model fields, API payload keys, and JSON/BSON mapping are defined in [Backend API Specification](src/go/cmd/api/SPEC.md).

Cross-service persistence directive:
- when reading from or writing to MongoDB for entities covered by the shared schema, services and workers must use the models defined in `src/go/internal/proto/common/common.proto` as the canonical contract;
- ad hoc BSON/JSON shapes for canonical entities should be avoided because they can drift from the shared schema and break silently when the model evolves;
- service-local raw BSON fields are allowed only for explicitly documented non-proto extensions, and those exceptions must be recorded in the relevant service specification.

Companies and identities are independent entities. Every identity can rank and score all discovered jobs; identities keep their own roles and job preferences so the same user can describe different professional profiles precisely.

Identities also store weighted job preferences. These preferences are used by the AI scoring flow to evaluate whether a job description matches the kind of work the user wants.

Collections are linked through document IDs:
- job descriptions link to companies;
- job-preference scores link to job descriptions and identities, with one `job-preference-scores` document per `(job_id, identity_id)` and embedded per-preference results;

Queue message contract:
- user-scoped asynchronous payloads include `user_id` (equal to JWT `sub`);
- workers derive per-user DB name from `user_id` at runtime and must not accept user-controlled DB overrides.

Crawler-enriched company metadata may also include ATS linkage fields (`ats_provider`, `ats_slug`) used to drive ATS job extraction.

### Redis queues

Redis is used for:
- crawler-trigger jobs;
- crawler progress events used to update backend push streams;
- job-description scoring jobs;
- queued outgoing emails (login OTP/magic-link emails, saved-email verification OTPs, and scheduled job alert digests);
- temporary challenge state, magic-link token indexes, attempt counts, cooldowns, and send limits for login and saved-email verification OTPs.

Queue payload contracts are defined in [Backend API Specification](src/go/cmd/api/SPEC.md), [AI Scorer Specification](src/python/ai_scorer/SPEC.md), [SMTP Emailer Specification](src/go/cmd/emailer/SPEC.md), and [Job Alert Alerter Specification](src/go/cmd/alerter/SPEC.md).

## Frontend

The frontend is branded **"The Curator"** (subtitle: "AI Job Strategist"). It is an Angular application styled with Tailwind CSS using a Material Design 3 token palette, JWT tokens for authentication, and Material Symbols Outlined icons throughout.

### Navigation structure

Three primary routes are accessible from the persistent sidebar, plus Settings, a Guided Tour replay action, and Logout in the sidebar footer:

| Sidebar label | Route | Purpose |
|---|---|---|
| Home | `/dashboard` | User-focused landing hub: Getting Started checklist, plain-English search status, summary cards, and clickable Top Matches |
| Job Discovery | `/dashboard/job-discovery` | Ranked job feed, filters, profile-scoped search status, manual **Find Jobs** trigger, and job alerts |
| Job Profiles | `/dashboard/identities` | Job Profile cards for defining target roles, automatic job search opt-in, and weighted AI scoring preferences |
| Settings | `/dashboard/settings` | User-specific settings management (saved email and verification) |

Default redirect: `/dashboard` renders the Home view directly. The top app bar displays the current page title and a **Guided Tour** replay button, without non-functional placeholder controls.

### External-user terminology

While internal API routes, database collections, and models retain `Identity` and `crawl` naming, user-facing UI labels are softened for external users:
- `Dashboard` → **Home**
- `Identities` / `Curated Personas` → **Job Profiles** (with friendly **Profile Name**, auto-slugified behind the scenes)
- `Start Crawl` → **Find Jobs** (`Finding Jobs…` while active)
- `Scheduled crawls` → **Automatic job search**
- `Re-Rank Visible` / `Queue Score` → **Re-score Jobs** / **Re-score**
- `Total Jobs Scraped` → **Jobs Analyzed**
- `Top AI-Scored Jobs` → **Top Matches**

### First-login onboarding

On a user's first login (tracked per user in browser `localStorage`), the frontend guides them through the core loop (**Create a Job Profile → Find Jobs → Review AI-scored matches**):
1. **Welcome Modal**: brief 2-step overview with **Start Quick Tour** and **Skip for now**.
2. **4-Step Interactive Spotlight Tour**: dimmed backdrop highlighting targets across routes (**Job Profiles** nav → **New Profile** button → **Job Discovery** nav → **Find Jobs** button), replayable anytime via the **Guided Tour** button.
3. **State-Aware Getting Started Checklist** on **Home**: tracks real completion state (1. Create a Job Profile with at least one role, 2. Run first job search, 3. Optional job alert) and auto-collapses once core steps are complete or dismissed.

### Implemented capabilities
- authenticated Home experience with onboarding checklist, user-scoped search status, summary stats, and clickable Top Matches cards;
- first-login Welcome modal, 4-step cross-route Spotlight Tour, and Guided Tour replay;
- CRUD management for Job Profiles (roles, automatic search toggle, weighted preferences) and companies;
- user account settings at `/dashboard/settings` for storing, changing, and removing an optional email address in `user_settings`, plus six-digit OTP email verification delivered through the Redis email queue and SMTP emailer;
- feedback toasts for asynchronous operations;
- scheduled job alerts created from Job Discovery filters and managed from the Job Discovery page, with verified-email delivery, daily/weekly digests, and new/retired job reporting;
- admin-only global scheduler management and crawler telemetry at `/admin/settings`;
- dedicated logout action in the sidebar footer that clears the stored JWT and returns the user to `/login`.

### Admin crawler telemetry (`/admin/settings`)

Internal operational telemetry (global Redis queue backlog, cumulative discoveries by workflow, and last-completed-run workflow stats) is hosted exclusively in Admin Settings (`/admin/settings`) rather than the user-facing Home or Job Discovery views.

Workflow-visibility rules:
- The workflow stats widget shows the last completed result for each workflow independently; each workflow card reflects its own most recent completion regardless of which parent run it belonged to.
- Only `crawler_` workflows are included in this widget; `enrichment_` workflows are excluded.
- For each included workflow, Admin Settings shows:
	- `discovered_jobs`
	- `discovered_companies`
- `discovered_*` values represent persisted results only (`inserted + updated`), not raw pre-filter discovery candidates.
- If no workflow has ever completed, the widget shows an empty state.

### Future features (no mock-up yet)
- full crawler task administration UI;
- skeleton loaders;
- dark mode.

Routes, models, API usage, and frontend auth behavior are defined in [Frontend Specification](src/js/coverletter-frontend/src/app/SPEC.md).

## Authentication

User login supports two flows sharing a single canonical email-based identity model:
- **Primary flow (Email OTP & Magic Link)**: allow-listed users (`AUTH_ALLOWED_EMAILS`) request a sign-in email delivered asynchronously through the Redis email queue (`emails_to_send`) and SMTP emailer. Each email contains a one-click magic sign-in link (`APP_BASE_URL`) and a fallback 6-digit code bound to the same single-use, expiring Redis challenge.
- **Fallback flow (Email & Password)**: optional password-based login (`POST /api/login`) backed by `AUTH_USERS_JSON` (mapping normalized email addresses to passwords), intended for development and emergencies when email delivery is unavailable.
- **Admin login**: password-based login (`POST /api/admin/login`) for admin-only routes.

JWT contract:
- user JWT includes `sub` and `exp` and is verified with `JWT_SECRET`;
- user `sub` is derived deterministically from the normalized (trimmed, lowercased) email address (SHA-256 first 16 bytes, lowercase hex);
- admin JWT includes `sub`, `role: "admin"`, and `exp` and is verified with `ADMIN_JWT_SECRET`;
- per-user DB scope derives from `sub` (`cover_letter_<sub>`).

Post-login settings integration:
- on successful email OTP login, if the user's `user_settings` document has no email saved, the authenticated email is seeded as verified on a best-effort basis so features such as Job Alerts work immediately without re-verification; existing saved addresses are left untouched.

See [Backend API Specification](src/go/cmd/api/SPEC.md), [Auth Domain Specification](src/go/cmd/api/domains/auth/SPEC.md), and [Frontend Auth Specification](src/js/coverletter-frontend/src/app/features/auth/SPEC.md) for implementation details.
