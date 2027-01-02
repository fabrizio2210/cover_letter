# Settings Feature Specification

This file owns frontend behavior for user-scoped settings and admin global settings screens.

## Scope

- User settings: `settings.component.ts`, `settings.component.html`, `settings.component.css`
  - Route: `/dashboard/settings` (behind `authGuard`)
  - `core/services/user-settings.service.ts` provides user settings and email-verification HTTP calls.
- Admin settings: `admin-settings.component.ts` (and template/styles)
  - Route: `/admin/settings` (behind `adminGuard`)
  - Dedicated admin settings service calls `/api/admin/settings/scheduler` and admin crawler telemetry endpoints (`/api/admin/crawls/activity-summary`, `/api/admin/crawls/last-run/workflow-stats`, `/api/admin/crawls/workflow-cumulative-jobs`) with the admin JWT.

## Responsibilities

- Render the user's account settings page at `/dashboard/settings`.
- Let the authenticated user load, set, change, or remove an optional email address.
- Verify the saved email address with a six-digit code sent through the API.
- Render the admin global settings and operational telemetry page at `/admin/settings` for viewing live crawler scheduler status, toggling global scheduled crawling, and inspecting global queue backlogs and per-workflow crawler discovery stats.
- Keep user settings strictly isolated from admin-only global configuration and internal operational telemetry; never host admin settings or global queue telemetry inside `/dashboard/*`.

## Dependencies

- `src/js/coverletter-frontend/src/app/core/services/user-settings.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- `UserSettings` and `EmailVerificationCodeResponse` in `src/js/coverletter-frontend/src/app/shared/models/models.ts`

## Email Settings UX

- `/dashboard/settings` is the primary route for user settings.
- Show a loading state while `GET /api/settings` is pending.
- On load failure, hide/disable the email form and show a Retry action with a message that the saved email was not changed.
- Show an empty state when no email is saved.
- When an email is saved, show the saved address and its status (`Not verified` or `Verified`).
- Save is enabled only when the trimmed, lowercased input is non-empty, valid, changed from the saved address, and no request is in progress.
- Send `PUT /api/settings/email` with `{ "email": "<normalized address>" }`. Replace local state with the server response on success.
- On save failure, retain the entered address and show the server error message.
- Show an explicit Remove email action only when an email is saved. `DELETE /api/settings/email` is idempotent; replace local state with the server response on success.
- Removal failure retains the saved address and entered value and shows the error.
- Show feedback through `FeedbackService` after successful or failed save/removal.
- Changing or removing the email resets all in-progress verification UI.

## Email Verification UX

- A saved, unverified email shows an Email verification panel with a **Send verification code** action.
- A verified email shows the Verified badge and no verification panel or actions.
- Verification actions are disabled while the email input has unsaved changes; show “Save your new email address before verifying it.”
- `POST /api/settings/email/verification-code` takes no body. On `202`, show a six-digit code input and a server-driven resend countdown.
- The code input accepts digits only, is limited to six characters, uses `inputmode="numeric"`, and `autocomplete="one-time-code"`.
- The code is never persisted in browser storage.
- `Verify email` is enabled only for exactly six digits when no request is active and there are no unsaved email edits.
- `POST /api/settings/email/verify` sends `{ "code": "<six digits>" }`.
- On success, update local settings from the response, clear verification state, show Verified, and announce success through feedback.
- On `400`, keep the code form open, clear the entered code, and show the generic invalid/expired message.
- On `429` from verification, the attempt limit was exhausted: leave code entry, clear the code and notice, and show the error so the user can request a new code.
- On `409` from send or verification, refresh settings from the server so the page reflects current verification/email state; show the server message as error feedback.
- On send `202`, show “We sent a 6-digit code to …” and start the resend countdown.
- On send `429` with `verification_pending=true`, open code entry for the already-sent code and start the server-provided countdown, so reloading the page does not hide an active challenge.
- On send `429` with `verification_pending=false`, do not open code entry; show the error and disable sending until `retry_after_seconds` elapses.
- A resend after the countdown replaces the previous code; clear the entered code and show a new-code notice.
- Countdowns are display hints only; the API enforces all limits. Timers are cleared when verification state resets, on success, or when the component is destroyed.

## Email Validation (client-side convenience only)

The server remains authoritative. The client accepts addresses up to 254 characters with a local part up to 64 characters, matching a trimmed, lowercased single `local@domain` shape without spaces.

## Admin Settings UX (`/admin/settings`)

- Route `/admin/settings` is guarded by `adminGuard` and uses the admin JWT (`ADMIN_JWT_SECRET` scope).
- On load, call `GET /api/admin/settings/scheduler` and display a loading state while pending; on failure, show an error banner with a Retry action.
- Display a **Crawler Scheduler** card showing:
  - **Live status badge**: `Enabled`, `Disabled`, `Overridden by environment`, or `Scheduler offline` derived from `scheduler_online`, `env_override_active`, and `effective_enabled`.
  - **Environment override warning**: when `env_override_active === true`, clearly inform the admin that `CRAWLER_SCHEDULER_ENABLED=0` overrides the saved toggle so scheduled crawls will not run until enabled in deployment configuration.
  - **Global toggle**: enables/disables `scheduled_crawl_enabled` via `PUT /api/admin/settings/scheduler` with `{ "scheduled_crawl_enabled": boolean }`. Replace local state with the server response and surface feedback through `FeedbackService`.
  - **Read-only schedule & runtime details**: configured UTC `cron` expression, `running` indicator, `heartbeat_at`, `next_tick_at`, `last_tick_at`, `active_runs`, `queued_triggers`, and `last_tick_summary` counts (enqueued, skipped by category, errors).
  - **Refresh action** to re-fetch scheduler status and crawler telemetry on demand.
- Admin operational telemetry, **Job Discovery Health**, heuristic outcomes, and metric explanations are owned by `/admin/dashboard` (see `features/admin/SPEC.md`); `/admin/settings` remains focused on the scheduler toggle and status.
- Older telemetry contract retained for reference:
  - **Global Queue Backlog & Active Workflows** (`GET /api/admin/crawls/activity-summary`): active workflows across runs and live global Redis queue depths (`crawler_trigger`, `crawler_ycombinator`, `crawler_hackernews`, `crawler_ats_job_extraction`, `crawler_levelsfyi`, `crawler_4dayweek`, `crawler_enrichment_ats`, `enrichment_heuristic_careers`, `enrichment_retiring_jobs`, `job_scoring`), with a `"No pending work"` state when empty.
  - **Cumulative Discoveries by Workflow** (`GET /api/admin/crawls/workflow-cumulative-jobs`): all-time persisted counter cards for each `crawler_` workflow in stable dashboard workflow order (companies for `crawler_ycombinator`, jobs for other crawler workflows).
  - **Last Completed Run per Workflow** (`GET /api/admin/crawls/last-run/workflow-stats`): per-`crawler_` workflow cards showing `discovered_jobs` and `discovered_companies` from each workflow's latest completed run, plus overall completion timestamp and empty state when no crawl has completed yet.
  - Telemetry fetch failures must degrade gracefully without blocking the **Crawler Scheduler** card or toggle.

## Out Of Scope

- Email-based login.
- Cross-user email uniqueness.
- Persisting verification codes or pending-challenge state in browser storage.
- Delivery receipts.
- Editing `CRAWLER_SCHEDULER_CRON` from the Admin Settings UI (cron cadence remains env-driven).
