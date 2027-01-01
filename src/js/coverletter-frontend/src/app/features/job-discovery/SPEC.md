# Job Discovery Feature Specification

This file owns frontend behavior for job discovery, ranking, manual job search triggering, and user-scoped search status display.

## Scope
- `job-discovery.component.ts/html/css`
- `job-discovery-alerts.component.ts/html/css`
- Route: `/dashboard/job-discovery`

## Responsibilities
- Render ranked job feed and search/filter controls.
- Maintain selected Job Profile (`identity`) context for job searches and AI scoring views.
- Trigger job searches with `POST /api/crawls`.
- Consume active crawl/scoring snapshots and live SSE updates to surface plain-English search status.
- Render embedded job preference scores and manage scheduled job alerts.

## Dependencies
- `src/js/coverletter-frontend/src/app/core/services/api.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/identity-context.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/job-alerts.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/user-settings.service.ts`
- `src/js/coverletter-frontend/src/app/shared/utils/workflow-utils.ts`

## UX Rules
- **Softened external-user copy**:
  - Label the identity selector **Job Profile** (displaying the friendly profile name when present, falling back to `identity`).
  - Label the primary crawl trigger button **Find Jobs** (and **Finding Jobs…** while active for the selected profile); keep **Find Jobs** as the single primary CTA in the header.
  - Soften re-ranking buttons (`Re-Rank Visible` → **Re-score Jobs** as a secondary/ghost action; `Queue Score` → **Re-score**).
- **Remove dead controls and internal telemetry**:
  - Do **not** render the non-functional `Filter Options` button or the unused `AI Skill Gap Analysis` toggle.
  - Do **not** render **Global Queue Backlog** counts or raw internal workflow IDs (`crawler_ycombinator`, `crawler_ats_job_extraction`, etc.) in the sidebar; global queue telemetry belongs exclusively in `/admin/settings`.
  - Replace the crawler activity block in the left sidebar with a simple, plain-English **Search Status** card scoped to the selected Job Profile (e.g., idle/ready state vs. active *"Finding jobs… AI scoring runs automatically"* state).
- **Cold-start empty state**:
  - When the user has 0 Job Profiles (`identities.length === 0`), replace the generic `"No jobs match the current filters."` message with a clear onboarding empty state explaining that a Job Profile is needed first, with a direct CTA button linking to `/dashboard/identities`.
- **Deep-linking & onboarding integration**:
  - Support selecting a specific job via query parameter (e.g., `jobId`) so clicking a **Top Matches** card on Home opens that job directly in the detail panel.
  - Expose a stable spotlight tour target selector (e.g., `data-tour="find-jobs-btn"`) on the **Find Jobs** button for Step 4 of the Spotlight Tour.
- Crawl controls are profile-scoped (`identity_id`).
- When crawl and scoring are both active, crawl progress has precedence in shared progress UI.
- Job Discovery is the primary route for manual job search triggering.
- Job Discovery covers discovery and ranking only; it exposes no cover-letter creation actions.
- The Job Discovery activity state hides `enrichment_retiring_jobs` entries; that workflow is treated as background cleanup for this page.
- Job-update SSE events from `enrichment_retiring_jobs` must still update the targeted job entry so stale/closed status changes remain visible without list-wide reload.
- Discovery Settings includes a `Minimum Score` filter (URL param `score_threshold`, range `0`–`5`) that always keeps jobs with `weighted_score >= score_threshold`; there is no filter mode selector.
- Discovery Settings includes a `Min Preferences Met` filter (URL param `min_preferences_met`) that filters jobs by the number of non-N/A preference scores; switching profile clears the filter.
- Job cards display an `X/Y prefs` badge showing non-N/A preference count over total scored preferences when preference scores are present.
- Job Discovery consumes the embedded `score` field returned on `GET /api/job-descriptions` items and does not fetch the full `job-preference-scores` collection on load; scoring completion reloads job descriptions.
- Job Discovery header exposes **Create Alert** and **Manage Alerts (N)** actions backed by `JobAlertsService`.
- **Create Alert** opens a modal populated from the active URL-driven filters (profile, company, search, score threshold, min preferences, remote-only, hide-closed), an auto-suggested name, and a Daily/Weekly cadence selector. Submit is disabled unless `user_settings.email_verified` is true, with a notice linking to `/dashboard/settings`; settings are refreshed whenever the modal opens.
- **Alerts onboarding hint**: first time the Job Discovery header has at least one Job Profile, show a lightweight, dismissible one-time hint anchored to the alert controls (`Get new matches by email`) explaining that Create Alert saves the current filters for Daily/Weekly digests. Persist dismissal per JWT `sub` in localStorage (`onboarding.alertsHintSeen:<sub>`), include a Settings link when email is unverified, open the Create Alert modal from the hint CTA, support Escape dismissal, and use a bottom-sheet layout on small screens. Expose `data-tour="create-alert-btn"` and `data-tour="manage-alerts-btn"` on the alert buttons.
- **Manage Alerts** opens a drawer listing saved alerts with cadence/state badges, filter chips, tracked job count, last checked/notified timestamps, and next run when available. Actions are **Apply Filter**, **Pause/Resume**, **Edit**, and **Delete**.
- Applying an alert filter updates the Job Discovery URL query parameters and profile context so the filter loads through the existing route-driven flow.
- Editing supports name, cadence, and **Replace filter with current filters**. The replacement control shows a snapshot-reset warning only when the current filter differs from the saved filter; saving without replacement never resets the tracked snapshot.
- Resume/Pause calls `PUT /api/job-alerts/:id` with only `enabled`; a `409` resume response refreshes verification state and shows a notice linking to `/dashboard/settings`.
