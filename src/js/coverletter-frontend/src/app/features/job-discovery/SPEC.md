# Job Discovery Feature Specification

This file owns frontend behavior for job discovery, ranking, crawl triggering, and progress display.

## Scope
- `job-discovery.component.ts/html/css`
- Route: `/dashboard/job-discovery`

## Responsibilities
- Render ranked job feed and search/filter controls.
- Maintain selected identity context for crawl and scoring views.
- Start crawls with `POST /api/crawls`.
- Consume active crawl/scoring snapshots and live SSE updates.
- Join jobs with `job-preference-scores` client-side.

## Dependencies
- `src/js/coverletter-frontend/src/app/core/services/api.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/identity-context.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/job-alerts.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/user-settings.service.ts`
- `src/js/coverletter-frontend/src/app/shared/utils/workflow-utils.ts`

## UX Rules
- Crawl controls are identity-scoped.
- When crawl and scoring are both active, crawl progress has precedence in shared progress UI.
- Job Discovery is the primary route for manual crawl triggering.
- Job Discovery covers discovery and ranking only; it exposes no cover-letter creation actions.
- The Job Discovery activity panel hides `enrichment_retiring_jobs` entries; that workflow is treated as background cleanup for this page.
- Job-update SSE events from `enrichment_retiring_jobs` must still update the targeted job entry so stale/closed status changes remain visible without list-wide reload.
- Discovery Settings includes a `Minimum Score` filter (URL param `score_threshold`, range `0`–`5`) that always keeps jobs with `weighted_score >= score_threshold`; there is no filter mode selector.
- Discovery Settings includes a `Min Preferences Met` filter (URL param `min_preferences_met`) that filters jobs by the number of non-N/A preference scores; switching identity clears the filter.
- Job cards display an `X/Y prefs` badge showing non-N/A preference count over total scored preferences when preference scores are present.
- Job Discovery consumes the embedded `score` field returned on `GET /api/job-descriptions` items and does not fetch the full `job-preference-scores` collection on load; scoring completion reloads job descriptions.
- Job Discovery header exposes **Create Alert** and **Manage Alerts (N)** actions backed by `JobAlertsService`.
- **Create Alert** opens a modal populated from the active URL-driven filters (identity, company, search, score threshold, min preferences, remote-only, hide-closed), an auto-suggested name, and a Daily/Weekly cadence selector. Submit is disabled unless `user_settings.email_verified` is true, with a notice linking to `/dashboard/settings`; settings are refreshed whenever the modal opens.
- **Manage Alerts** opens a drawer listing saved alerts with cadence/state badges, filter chips, tracked job count, last checked/notified timestamps, and next run when available. Actions are **Apply Filter**, **Pause/Resume**, **Edit**, and **Delete**.
- Applying an alert filter updates the Job Discovery URL query parameters and identity context so the filter loads through the existing route-driven flow.
- Editing supports name, cadence, and **Replace filter with current filters**. The replacement control shows a snapshot-reset warning only when the current filter differs from the saved filter; saving without replacement never resets the tracked snapshot.
- Resume/Pause calls `PUT /api/job-alerts/:id` with only `enabled`; a `409` resume response refreshes verification state and shows a notice linking to `/dashboard/settings`.
