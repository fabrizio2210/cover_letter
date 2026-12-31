# Identities Feature Specification

This file owns frontend behavior for identity management and preference editing.

## Scope
- `identities.component.ts/html/css`
- Route: `/dashboard/identities`

## Responsibilities
- Render identity cards and edit/create/delete flows.
- Manage discovery roles, optional per-identity `scheduled_crawl_enabled` toggle (`PUT /api/identities/:id/scheduled-crawl`, defaulting to enabled when omitted), and scoring preferences.
- Keep identity editing self-contained to this feature.

## Dependencies
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- Shared interfaces in `src/js/coverletter-frontend/src/app/shared/models/models.ts`

## UX Rules
- Roles define crawler discovery scope.
- Preferences define scoring behavior.
- Identity-specific editing should not leak into unrelated routes.
