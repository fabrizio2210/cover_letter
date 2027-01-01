# Identities Domain Specification

This file is the authoritative reference for identity handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints:
- GET /api/identities
- POST /api/identities
- DELETE /api/identities/:id
- PUT /api/identities/:id/description
- PUT /api/identities/:id/name
- PUT /api/identities/:id/roles
- PUT /api/identities/:id/preferences
- PUT /api/identities/:id/scheduled-crawl

Database ownership:
- `identities` is a per-user collection in `cover_letter_<sub>`.
- `sub` comes from authenticated JWT claims and is not user-overridable.

## Model Contract

### Identity

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `id` | `_id` | `string` | Hex ObjectID; omitted on insert |
| `identity` | `identity` | `string` | Internal identifier string |
| `name` | `name` | `string` | Display name |
| `description` | `description` | `string` | |
| `roles` | `roles` | `[]string` | Optional manual role list for crawler discovery scope |
| `scheduled_crawl_enabled` | `scheduled_crawl_enabled` | `optional bool` | Optional per-identity scheduler override in `common.proto`. Defaults to `true` (enabled) when omitted. |

Roles and preferences boundary:
- `roles` define crawler discovery scope.
- `preferences` define scoring behavior.

Scheduled crawl override boundary:
- Three-tier enablement precedence (highest to lowest):
  1. `CRAWLER_SCHEDULER_ENABLED=0` environment kill-switch unconditionally disables scheduled crawling.
  2. Global Admin Settings toggle (`cover_letter_global.global_settings`, `_id: "crawler_scheduler"`) disables scheduled crawling for all identities when `false` (defaults to `true` when absent).
  3. Per-identity `scheduled_crawl_enabled` (defined as `optional bool scheduled_crawl_enabled` on `Identity` in `common.proto`) defaults to `true` when omitted and opts that identity out when `false`.
- Cron timing remains configured globally via `CRAWLER_SCHEDULER_CRON`.

### IdentityPreference

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `key` | `key` | `string` | Stable preference identifier |
| `guidance` | `guidance` | `string` | Human-friendly preference guidance |
| `weight` | `weight` | `number` | Used in deterministic aggregate ranking |
| `enabled` | `enabled` | `bool` | Disabled preferences are ignored by scoring |

Validation rules:
- `name`: required, trimmed non-empty, maximum `100` characters.
- `description`: maximum `4,000` characters.
- `roles`: maximum `15` entries; each entry is trimmed, must be `2..80` characters, and is deduplicated case-insensitively keeping the first occurrence order/casing.
- `scheduled_crawl_enabled`: optional boolean; omitted on create leaves the field unset (scheduled crawling defaults to enabled).

Payload whitelisting:
- `POST /api/identities` only accepts `name`, `description`, `roles`, and `scheduled_crawl_enabled`.
- Unknown fields (including legacy `identity`, `preferences`, `_id`, and `id`) are ignored and not persisted on new documents.
- Updates validate `name`, `description`, and `roles` with the same rules before writing.

## HTTP Contract

Common rules:
- Auth required for all endpoints in this domain.
- `:id` must be a MongoDB hex ObjectID string.

### GET /api/identities

Response `200`: array of `Identity`. Legacy `field`, `field_id`, `fieldInfo`, and `field_info` keys are ignored and stripped from responses.

### POST /api/identities

Request (whitelisted fields only):

```json
{
	"name": "string",
	"description": "string",
	"roles": ["string", "string"],
	"scheduled_crawl_enabled": true
}
```

`scheduled_crawl_enabled` is optional on creation; when omitted, the identity defaults to scheduled crawling enabled.

Rules:
- `name` is required and trimmed before storage.
- Validation errors return `400`.
- Creating an identity when the user already has `MAX_IDENTITIES_PER_USER` identities (default `10`) returns `409 Conflict`. The count+insert is serialized per user. Invalid or non-positive configured values fall back to `10`.

Response `201`: created `Identity` with `id` populated.

### PUT /api/identities/:id/roles

Request:

```json
{ "roles": ["string"] }
```

Response `200`:

```json
{ "message": "Identity updated successfully" }
```

Rules:
- This endpoint replaces the full roles list.
- Role order is preserved as provided.

### PUT /api/identities/:id/scheduled-crawl

Request:

```json
{ "scheduled_crawl_enabled": false }
```

Response `200`:

```json
{ "message": "Identity updated successfully" }
```

Rules:
- Updates the identity's `scheduled_crawl_enabled` boolean field (`optional bool` in `common.proto`).
- Does not enqueue or cancel crawls directly; the scheduler reads the updated value on its next tick.

### DELETE /api/identities/:id

Response `200`:

```json
{ "message": "Identity deleted successfully" }
```

### PUT /api/identities/:id/description

Request:

```json
{ "description": "string" }
```

Response `200`:

```json
{ "message": "Identity updated successfully" }
```

### PUT /api/identities/:id/name

Request:

```json
{ "name": "string" }
```

Response `200`:

```json
{ "message": "Identity updated successfully" }
```

### PUT /api/identities/:id/preferences

Request:

```json
{
	"preferences": [
		{
			"key": "remote_work",
			"guidance": "Prefer fully remote roles over hybrid ones.",
			"weight": 2,
			"enabled": true
		}
	]
}
```

Response `200`:

```json
{ "message": "Identity updated successfully" }
```

Rules:
- Preference keys must be unique inside one identity.
- This endpoint replaces the full preference list.
- Preference updates are applied with immediate bulk recompute semantics for existing score documents of that identity.

Preference update lifecycle:
1. Compute key sets from old and new lists:
	- `updated_keys`: keys present in both lists where `guidance`, `weight`, or `enabled` changed.
	- `removed_keys`: keys present in old list and absent from new list.
2. Persist the new identity preference list.
3. Load all `job-preference-scores` documents for that `identity_id`.
4. For each loaded score document:
	- remove embedded `preference_scores` entries with `preference_key` in `removed_keys`;
	- for embedded entries with `preference_key` in `updated_keys`, refresh `preference_weight` from the new identity preference;
	- when `guidance` changed for a key in `updated_keys`, recompute that single preference score and update its embedded snapshot (`preference_guidance`, `preference_weight`, `score`, `scored_at`);
	- recompute and persist `weighted_score` deterministically after all per-document mutations, excluding entries where `score_available=false` (N/A);
	- persist `weighted_score_available=false` when no entry remains available for weighting.
5. If a score document has zero remaining embedded `preference_scores` after removal, set `scoring_status` to `skipped` and persist `weighted_score = 0`.
6. When at least one preference's `guidance` changed, enqueue each loaded score document's `(user_id, job_id, identity_id)` request to the `job_scoring_queue` Redis sorted set using canonical compact sorted-key JSON and `ZADD NX` with the enqueue timestamp in Unix milliseconds. Identical waiting messages are idempotent duplicates; queue failures are logged without failing the identity update.
7. Rebuild the identity's materialized `top-job-lists` document (`entries` with `score` and `job`/`company_info` snapshots) after all score documents are updated (best-effort; failure is logged without failing the request).

Identity deletion rule:
- Deleting an identity also removes its `top-job-lists` document.

Removal lookup rule:
- Matching for cleanup must use `preference_key` only.

## Implementation

- Canonical behavior is implemented in `domains/identities/handlers.go`.


