# Settings Feature Specification

This file owns frontend behavior for user-scoped settings screens.

## Scope

- `settings.component.ts`, `settings.component.html`, `settings.component.css`
- Route: `/dashboard/settings`
- `core/services/user-settings.service.ts` provides settings and email-verification HTTP calls.
- `fields-list.component.ts` is the admin-only global Fields editor, hosted at `/admin/fields`.

## Responsibilities

- Render the user's account settings page.
- Let the authenticated user load, set, change, or remove an optional email address.
- Verify the saved email address with a six-digit code sent through the API.
- Keep user settings isolated from admin-only global configuration.
- Never host global fields management inside `/dashboard/settings`.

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

## Out Of Scope

- Email-based login.
- Cross-user email uniqueness.
- Persisting verification codes or pending-challenge state in browser storage.
- Delivery receipts.
- Admin fields management; that lives at `/admin/fields` behind `adminGuard` and uses `/api/admin/fields`.
