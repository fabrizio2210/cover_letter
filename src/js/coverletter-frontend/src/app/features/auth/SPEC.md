# Auth Feature Specification

This file owns frontend behavior for authentication screens and auth entry routing.

> Parent index: `../../SPEC.md`
> Backend contract: `../../../../../../../go/cmd/api/domains/auth/SPEC.md`

## Scope

- `login.component.ts` / `login.component.html`
- `login-verify.component.ts` (and template, or equivalent magic-link callback component)
- `admin-login.component.ts`
- Route: `/login`
- Route: `/login/verify`
- Route: `/admin/login`

## Responsibilities

- Provide an email-first OTP & magic-link user login flow on `/login`.
- Automatically complete magic-link sign-in on `/login/verify` via `POST /api/auth/otp/verify-link`.
- Conditionally expose an email/password fallback on `/login` when `GET /api/auth/config` reports `password_login_enabled: true`.
- Provide password-only admin login on `/admin/login` calling `POST /api/admin/login` with `{ password }`.
- Persist user/admin JWTs through `AuthService` with separate scopes.
- Redirect successful user login to `/dashboard` and successful admin login to `/admin/settings`.
- Render login errors inline using generic messaging (no allow-list or account enumeration).

## Dependencies

- `src/js/coverletter-frontend/src/app/core/auth/auth.service.ts`
- `src/js/coverletter-frontend/src/app/core/auth/auth.interceptor.ts`
- `src/js/coverletter-frontend/src/app/core/auth/auth.guard.ts`
- Auth request/response types in `src/js/coverletter-frontend/src/app/shared/models/models.ts`

---

## User Login UX (`/login`)

### 1. Default Mode — Email OTP Request

- Renders an email input (`type="email"`, `autocomplete="email"`) and a primary **Send sign-in link** submit button.
- Client-side validation mirrors the Settings email convenience check (trimmed, lowercased single `local@domain` shape, max 254 chars, local part max 64 chars); the server remains authoritative.
- Submitting calls `POST /api/auth/otp/request` with `{ "email": "<normalized address>" }`.
- On `202`:
  - Transition to the **Check your email** confirmation view.
  - Display generic non-enumerating text (e.g., *"If this email is authorized, we sent a sign-in link and code to `<email>`."*) and instruct the user to click the link in their email.
  - Start a server-driven resend countdown using `resend_after_seconds`.
  - Provide a **Resend email** action (disabled while the countdown is active or a request is in flight) and a **Use a different email** link to return to the email input and reset challenge UI state.
- On `429` from request:
  - Transition to (or stay on) the confirmation view, show the server error message, and start the resend countdown using `retry_after_seconds` so the user can still use an already-received link/code or wait to resend.
- On `400` or `503`:
  - Stay on the email input, retain the entered email, and display the inline error message.

### 2. Hidden Manual Code Fallback (within Confirmation View)

- Entering the 6-digit code manually is secondary to clicking the magic link and must stay **hidden by default** in the confirmation view.
- Show a discreet toggle link such as **"Use the code provided instead"**.
- Clicking that link reveals:
  - A 6-digit code input accepting digits only, limited to 6 characters, with `inputmode="numeric"` and `autocomplete="one-time-code"`.
  - A **Verify code** submit button enabled only when exactly 6 digits are entered and no request is active.
- The code is never persisted in `localStorage`, `sessionStorage`, or URL state.
- Submitting calls `POST /api/auth/otp/verify` with `{ "email": "<normalized address>", "code": "<six digits>" }`.
- On `200`: store the returned user JWT via `AuthService`, clear timers/state, and navigate to `/dashboard`.
- On `400`: keep the code input open, clear the entered code, and show the inline error (*"Invalid or expired sign-in code"*).
- On `429` (attempt limit exhausted): collapse/hide the code input, clear the entered code, and show the server error prompting the user to request a new sign-in email.
- Resending a new sign-in email clears any entered code and notifies the user that a new link and code were sent (replacing the previous ones).

### 3. Conditional Email/Password Fallback

- On `/login` initialization, call `GET /api/auth/config` (`{ "password_login_enabled": boolean }`).
- Only when `password_login_enabled === true`, display a subtle secondary footer link **"Sign in with password"** (if the config call fails, default to hiding the link so OTP login remains unaffected).
- Clicking **"Sign in with password"** switches `/login` to the password form:
  - Inputs: **Email** (`type="email"`, `autocomplete="email"`) and **Password** (`type="password"`, `autocomplete="current-password"`).
  - Submitting calls `POST /api/login` with `{ "email": "<normalized address>", "password": "<password>" }`.
  - On `200`: store the returned user JWT via `AuthService` and navigate to `/dashboard`.
  - On `401`: render generic inline invalid-credentials messaging (no account enumeration).
  - On `403`: render an inline message that password login is disabled and offer returning to email link login.
  - Include a link **"Sign in with email link instead"** to switch back to the default OTP mode.

---

## Magic-Link Callback UX (`/login/verify`)

- Standalone public route reached from the sign-in link in the OTP email (`/login/verify?token=<token>`).
- On route activation:
  1. Read the `token` query parameter.
  2. Immediately remove `token` from the browser address bar (`router.navigate([], { replaceUrl: true, queryParams: {} })`) so the raw token does not persist in browser history.
  3. If `token` is missing or blank, show the invalid/expired error state immediately without calling the API.
  4. Otherwise show a loading state (*"Signing you in..."*) and send `POST /api/auth/otp/verify-link` with `{ "token": "<token>" }`.
- On `200`: store the returned user JWT via `AuthService` and navigate to `/dashboard` (`replaceUrl: true`).
- On `400` (invalid, expired, or already-used link): render an inline error state (*"This sign-in link is invalid or has expired."*) with a button linking back to `/login` to request a new email.
- On `503` or network error: render a clear temporary-error message with a link back to `/login`.

---

## Admin Login UX (`/admin/login`)

- Unchanged: standalone password-only form calling `POST /api/admin/login` with `{ "password": "..." }`, storing the admin JWT in its separate scope, and redirecting to `/admin/settings`.

---

## Auth Interceptor and Routing Rules

- `/login`, `/login/verify`, and `/admin/login` are standalone public routes; no user dashboard shell renders on any of them.
- `auth.interceptor.ts` must treat all public auth endpoints as unauthenticated (do not attach a stale JWT and do not trigger a 401 redirect loop):
  - `/api/login`
  - `/api/admin/login`
  - `/api/auth/config`
  - `/api/auth/otp/request`
  - `/api/auth/otp/verify`
  - `/api/auth/otp/verify-link`
- All countdown timers on `/login` are display hints only (the API enforces all limits) and must be cleared when switching modes, resetting email, succeeding, or destroying the component.
