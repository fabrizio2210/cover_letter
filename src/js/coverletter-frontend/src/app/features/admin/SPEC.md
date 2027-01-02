# Admin Feature Specification

This file owns admin-only navigation and dashboard behavior.

## Scope

- `admin-nav.component.ts` — admin navigation between Dashboard and Settings.
- `admin-dashboard.component.ts/html/css` — route `/admin/dashboard` (behind `adminGuard`).
- Uses `AdminSchedulerService` with the admin JWT for all admin telemetry calls.

## Dashboard Sections

- **Job Discovery Health** (`GET /api/admin/crawls/job-discovery-summary`):
  - ATS discovery funnel cards: ATS-resolved companies and ATS companies with open jobs (including conversion percentage when the denominator is non-zero). Heuristic-only tracked-company metrics live exclusively in the Heuristic Careers Discovery section.
  - Live job inventory cards: open jobs, new jobs (24h), new jobs (7d), closed jobs, and companies with open jobs (all sources).
  - Open jobs by platform list and an actionable list of up to 10 ATS-resolved companies with no open jobs.
  - Operations strip: never heuristic-checked companies and retry-due companies.
  - Shows the summary `generated_at` timestamp and degrades gracefully with Retry on fetch failure.
- **Heuristic Careers Discovery** (`GET /api/admin/crawls/heuristic-careers-summary`):
  - Outcome cards for heuristic-checked companies, ATS found, careers pages without supported ATS, JS shells, not found, and terminal failures.
  - Detected unsupported vendors (top vendor hints grouped by vendor, showing careers-page-found vs other-outcome counts) and supported ATS lists with empty states.
- **Crawler Telemetry & Queues**:
  - Crawler Scheduler card (`GET /api/admin/settings/scheduler`).
  - Global Queue Backlog & Active Workflows (`GET /api/admin/crawls/activity-summary`), including queue depths for `crawler_trigger`, `crawler_ycombinator`, `crawler_hackernews`, `crawler_ats_job_extraction`, `crawler_levelsfyi`, `crawler_4dayweek`, `crawler_enrichment_ats`, `enrichment_heuristic_careers`, `enrichment_retiring_jobs`, and `job_scoring`.
  - Cumulative Discoveries by Workflow (`GET /api/admin/crawls/workflow-cumulative-jobs`), including New/Updated breakdown when split counters are available.
  - Last Completed Run per Workflow (`GET /api/admin/crawls/last-run/workflow-stats`), including persisted inserted/updated job and company counts, completion time, duration, and run ID.
  - Recent Workflow Runs (`GET /api/admin/crawls/workflow-runs?limit=20`), newest-first completed and failed runs with status, duration, new/updated counts, skipped/failed counts, failure reason, and run ID, with loading/error/empty states and Retry.
- **Metric explanations**:
  - Every key metric has an inline `app-metric-info` info button explaining definition, calculation, source, and operator action.
  - Info popovers are click/keyboard accessible (`aria-expanded`, Escape to close, click outside to close) and are not hover-only.
  - Each major telemetry section includes a collapsible **How to read these metrics** guide highlighting caveats such as cumulative counters including updates, the New/Updated split starting at telemetry rollout, and last-run/history being persisted in MongoDB.
- **Refresh** reloads scheduler status, queue/workflow telemetry, heuristic summary, and job discovery summary independently.

## UX Rules

- Keep all internal queue/workflow telemetry and metric explanations strictly admin-only.
- Do not expose per-user identities, emails, or job records in admin aggregates.
- Workflow labels must cover all known workflow IDs and fall back to the workflow ID rather than mislabeling unknown workflows as `Queued`.
