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
