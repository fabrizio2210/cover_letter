# Settings Domain Specification

This file is the authoritative reference for user-scoped settings handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints:
- GET /api/settings
- PUT /api/settings/email
- DELETE /api/settings/email

OTP delivery and email verification are not implemented in this slice.

## Storage Contract

Per-user database: `cover_letter_<sub>`, where `sub` is the authenticated user JWT claim.

Collection: `user_settings`

Singleton document:

```json
{
  "_id": "default",
  "email": "owner@example.com",
  "email_verified": false,
  "created_at": { "seconds": 1798626600, "nanos": 0 },
  "updated_at": { "seconds": 1798626600, "nanos": 0 }
}
```

- `email_verified_at` is present only while the current address is verified.
- A missing document represents default settings and is not created by `GET`.
- Changing the email, or removing it, resets `email_verified` to `false` and removes `email_verified_at`.
- Saving the same normalized email is a no-op that preserves verification state and timestamps.
- `email_verified`, `email_verified_at`, `created_at`, and `updated_at` are server-managed.
- Verification fields are reserved for a later iteration; this slice never sets them to verified.

## Model Contract

The canonical wire model is `common.UserSettings` in `common.proto`:

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `email` | `email` | `string` | Normalized address; empty string when unset |
| `email_verified` | `email_verified` | `boolean` | Server-managed; always `false` in this iteration |
| `email_verified_at` | `email_verified_at` | timestamp or `null` | Server-managed; absent unless verified |
| `created_at` | `created_at` | timestamp or `null` | Set on first write |
| `updated_at` | `updated_at` | timestamp or `null` | Updated when email content changes |

`PUT /api/settings/email` binds to `common.UpdateUserSettingsEmailRequest`, which contains only `email`. Client-supplied verification fields and timestamps are ignored. Responses explicitly include all five keys, with `null` for unset timestamps.

Timestamp JSON uses the shared `{ "seconds": ..., "nanos": ... }` format.

## Validation

The server trims and lowercases the submitted address before validation.

Rejected with `400`:
- missing, empty, or whitespace-only email;
- malformed addresses, display-name forms, or multiple addresses;
- addresses longer than 254 characters;
- local parts longer than 64 characters.

## HTTP Contract

All endpoints require a valid user JWT. The database derives from the JWT `sub`; there is no user or database identifier in the request. Missing user context returns `401`.

### GET /api/settings

Returns the current settings, or defaults when no document exists.

Response `200`:

```json
{
  "email": "",
  "email_verified": false,
  "email_verified_at": null,
  "created_at": null,
  "updated_at": null
}
```

### PUT /api/settings/email

Request:

```json
{ "email": "Owner@Example.COM" }
```

Sets or changes the email, stores it normalized, and returns the resulting settings.

Response `200`: `UserSettings`.

- New address: `email_verified=false`, `email_verified_at=null`, `updated_at` set; `created_at` is set on first creation.
- Same normalized address: existing settings are returned unchanged without a write.
- Different address: verification state is reset atomically with the email update.

Errors:
- `400` malformed JSON or invalid address.
- `500` storage failure.

### DELETE /api/settings/email

Removes the email and resets verification state while keeping the singleton document. Idempotent: a missing document or already-empty email returns current/default settings without a write.

Response `200`: resulting `UserSettings` with `email=""` and `email_verified=false`.

Errors:
- `500` storage failure.

## Explicitly Out Of Scope

- Sending OTP codes or any email.
- OTP generation, storage, expiry, attempt limits, or rate limiting.
- Endpoints or UI that verify an address.
- Cross-user email uniqueness and email-based login.
