# Settings Feature Specification

This file owns frontend behavior for user-scoped settings screens.

## Scope

- `settings.component.ts`, `settings.component.html`, `settings.component.css`
- Route: `/dashboard/settings`
- `core/services/user-settings.service.ts` provides the settings HTTP calls.
- `fields-list.component.ts` is the admin-only global Fields editor, hosted at `/admin/fields`.

## Responsibilities

- Render the user's account settings page.
- Let the authenticated user load, set, change, or remove an optional email address.
- Keep user settings isolated from admin-only global configuration.
- Never host global fields management inside `/dashboard/settings`.

## Dependencies

- `src/js/coverletter-frontend/src/app/core/services/user-settings.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- `UserSettings` in `src/js/coverletter-frontend/src/app/shared/models/models.ts`

## UX Rules

- `/dashboard/settings` is the primary route for user settings.
- Show a loading state while `GET /api/settings` is pending.
- On load failure, hide/disable the email form and show a Retry action with a message that the saved email was not changed.
- Show an empty state when no email is saved.
- When an email is saved, show the saved address and its verification status (`Not verified` in this iteration).
- Save is enabled only when the trimmed, lowercased input is non-empty, valid, changed from the saved address, and no request is in progress.
- Send `PUT /api/settings/email` with `{ "email": "<normalized address>" }`. Replace local state with the server response on success.
- On save failure, retain the entered address and show the server error message.
- Show an explicit Remove email action only when an email is saved. `DELETE /api/settings/email` is idempotent; replace local state with the server response on success.
- Removal failure retains the saved address and entered value and shows the error.
- Show feedback through `FeedbackService` after successful or failed save/removal.
- Display a note that email verification is not available yet.

## Email Validation (client-side convenience only)

The server remains authoritative. The client accepts addresses up to 254 characters with a local part up to 64 characters, matching a trimmed, lowercased single `local@domain` shape without spaces.

## Out Of Scope

- OTP generation, display, resend, or verification UI.
- Verification-code requests or any email-sending action.
- Changing verification status from the client.
- Admin fields management; that lives at `/admin/fields` behind `adminGuard` and uses `/api/admin/fields`.
