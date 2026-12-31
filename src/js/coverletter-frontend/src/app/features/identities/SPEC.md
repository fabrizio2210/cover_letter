# Job Profiles (Identities) Feature Specification

This file owns frontend behavior for Job Profile (`Identity`) management and AI scoring preference editing.

## Scope
- `identities.component.ts/html/css`
- Route: `/dashboard/identities`

## Responsibilities
- Render Job Profile cards and create/edit/delete flows backed by `/api/identities`.
- Manage target roles (`roles`), optional per-profile **Automatic job search** toggle (`scheduled_crawl_enabled` via `PUT /api/identities/:id/scheduled-crawl`, defaulting to enabled when omitted), and weighted AI scoring preferences (`preferences`).
- Keep Job Profile editing self-contained to this feature.

## Dependencies
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- Shared interfaces in `src/js/coverletter-frontend/src/app/shared/models/models.ts`

## UX Rules
- **Softened external-user copy**:
  - Present the page as **Job Profiles** (replacing internal terms like *Identities*, *Curated Personas*, and *Identity slug*).
  - Label `roles` as **Target Roles** with clear context that roles control which jobs are searched for.
  - Label `preferences` as **What Matters to You (AI Scoring Preferences)** with clear context that preferences and weights (1–5) control how the AI scores each job.
  - Label the per-profile `scheduled_crawl_enabled` toggle as **Automatic job search** (*"Automatically check for new matching jobs on a schedule."*).
- **No placeholder stats**: Remove the hardcoded `Matches: —` and `Affinity: —` placeholder quick-stats block from profile cards.
- **Streamlined New Job Profile modal**:
  - Prompt for a friendly **Profile Name** (required; displayed as the card title/name and auto-slugified behind the scenes for the API `identity` slug field), **Target Roles** (comma-separated, required/encouraged), and an optional short bio/focus (`description`).
  - Provide optional clickable **Quick-add AI preferences** starter chips (e.g., *Remote work*, *Tech stack*, *Salary / Company stage*) right inside the creation modal so first-time users can understand how `key` + `guidance` + weight work and save initial preferences in one pass without needing an immediate second edit step.
  - When quick-add preferences are included at creation time, persist them via `PUT /api/identities/:id/preferences` immediately after `POST /api/identities` succeeds.
- **Onboarding integration**:
  - Expose a stable spotlight tour target selector (e.g., `data-tour="new-profile-btn"`) on the primary **New Profile** button for Step 2 of the Spotlight Tour.
- Roles define crawler discovery scope; preferences define scoring behavior.
- Profile-specific editing should not leak into unrelated routes.
