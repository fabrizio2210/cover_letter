# Companies Domain Specification

This file is the authoritative reference for company handlers under this domain slice.

> Parent index: ../../SPEC.md

## Scope

Owned endpoints:
- GET /api/companies
- POST /api/companies
- PUT /api/companies/:id
- DELETE /api/companies/:id

Database ownership:
- `companies` is a global collection in `cover_letter_global`.
- Company endpoints do not use per-user Mongo databases.

## Model Contract

### Company

The proto message does not include ATS enrichment fields. They are stored as raw BSON fields and may be written by crawler workflows.

| JSON key | BSON key | Type | Notes |
|---|---|---|---|
| `id` | `_id` | `string` | Hex ObjectID; omitted on insert |
| `name` | `name` | `string` | |
| `description` | `description` | `string` | |
| `canonical_name` | `canonical_name` | `string` | Crawler-managed normalized name used for idempotent company upserts |
| `discovery_sources` | `discovery_sources` | `[]CompanyDiscoverySource` | Crawler-managed source attribution metadata |
| `ats_provider` | `ats_provider` | `string` | Nullable; one of `greenhouse`, `lever`, `ashby`. Not in proto |
| `ats_slug` | `ats_slug` | `string` | Nullable provider slug used for ATS extraction. Not in proto |

Proto-first rules:
- Use `models.Company` as the schema source for proto-defined fields.
- If ATS fields become canonical, add them to `common.proto` and regenerate.
- Legacy `field`, `field_id`, `fieldInfo`, and `field_info` keys in stored documents are ignored and stripped from API responses.

## HTTP Contract

Common rules:
- Auth required for all endpoints in this domain.
- `:id` must be a MongoDB hex ObjectID string.

### GET /api/companies

Response `200`: array of `Company`.

### POST /api/companies

Request:

```json
{
	"name": "string",
	"description": "string",
	"ats_provider": "<greenhouse|lever|ashby or omit>",
	"ats_slug": "<provider slug or omit>"
}
```

Response `201`: created company document.

### PUT /api/companies/:id

Request (`name` and `description` required; ATS fields optional):

```json
{
	"name": "string",
	"description": "string",
	"ats_provider": "<greenhouse|lever|ashby or omit>",
	"ats_slug": "<provider slug or omit>"
}
```

Response `200`:

```json
{ "message": "Company updated successfully" }
```

Crawler interoperability note:
- Crawler workflows may update only `ats_provider` and `ats_slug` on existing companies.
- Legacy company documents may not include ATS fields and remain valid.

### DELETE /api/companies/:id

Response `200`:

```json
{ "message": "Company deleted successfully" }
```

## Implementation

- Canonical behavior is implemented in `domains/companies/handlers.go`.


