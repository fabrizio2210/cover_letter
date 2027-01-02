# cover-letter-frontend — Specification

**Authoritative reference for the cover-letter-frontend Angular application.**
Agents editing files in this folder MUST consult this file before making changes.

> Parent index: [\`../../../spec.md\`](../../../spec.md)
> Shared references: \`../../go/cmd/api/SPEC.md\`, \`../../python/web_crawler/SPEC.md\`

---

## 1. Purpose and Scope

The \`cover-letter-frontend\` is a single-page Angular application that allows users to manage their professional identities, discover job opportunities, and score them based on personal preferences.

---

## 2. Technical Stack

| Item | Value |
|---|---|
| Framework | Angular 20 |
| Language | TypeScript |
| Build Tool | Angular CLI (\`ng build\`) |
| Styling | Tailwind CSS / SCSS |
| API Integration | RESTful (Go backend), Server-Sent Events (SSE) for progress |

---

## 3. Core Models and Types

The application shares data models with the Go API. Key interfaces live in \`src/app/shared/models/models.ts\`.

### 3.1 Crawl and Scoring Progress

Crawl progress is tracked via SSE. The \`CrawlProgress\` type defines the status of background crawler workflows.

| Workflow ID | Description |
|---|---|
| \`crawler_ycombinator\` | Discovers companies from Y Combinator |
| \`crawler_hackernews\` | Discovers companies from Hacker News |
| \`enrichment_ats_enrichment\` | Enriches companies with ATS metadata |
| \`crawler_ats_job_extraction\` | Extracts jobs from ATS platforms |
| \`crawler_4dayweek\` | Extracts jobs from 4dayweek.io |
| \`crawler_levelsfyi\` | Extracts jobs from Levels.fyi |
| \`enrichment_retiring_jobs\` | Marks closed jobs and removes stale ones |
| \`enrichment_heuristic_careers\` | Discovers careers pages and supported ATS boards from company websites |

---

## 4. Features and Modules

- **Auth**: Email-first OTP & magic-link user login at `/login` and `/login/verify` (with a collapsed 6-digit code fallback and an optional email/password fallback shown only when enabled by `GET /api/auth/config`), plus separate admin password login at `/admin/login` using distinct JWT scopes. Successful user login redirects to `/dashboard`; successful admin login redirects to `/admin/settings`; non-admin visitors are redirected away by `adminGuard`.
- **Home (Dashboard)** (`/dashboard`): Simplified, user-focused landing experience with a state-aware Getting Started checklist, plain-English user-scoped search status, 3 summary cards (**Job Profiles**, **Jobs Analyzed**, **Top Matches**), and clickable **Top Matches** cards linking straight to the selected job in Job Discovery. Internal crawler workflow counters and global queue depths are excluded from `/dashboard`.
- **Onboarding & Guided Tour**: First-login **Welcome Modal** + 4-step cross-route **Spotlight Tour** (**Job Profiles** → **New Profile** → **Job Discovery** → **Find Jobs**), persisted per user (`JWT sub`) in `localStorage` and replayable on demand via the **Guided Tour** control in the app shell.
- **Job Profiles** (`/dashboard/identities`): CRUD for user `Identity` profiles with softened copy, friendly Profile Name (auto-slugified for the API), target roles, optional per-profile **Automatic job search** toggle (`scheduled_crawl_enabled`), and weighted AI scoring preferences (including optional quick-add starter preferences during creation).
- **Job Discovery** (`/dashboard/job-discovery`): Trigger (**Find Jobs**) and monitor user-scoped job searches; browse AI-scored jobs, filter matches, re-score jobs, and manage scheduled email alerts. Internal global queue backlogs and non-functional placeholder controls are excluded.
- **Settings & Admin**: User-specific account settings at `/dashboard/settings` (`user_settings` scope): optional saved email address plus six-digit OTP email verification with resend cooldown and Verified/Not verified states; admin-only operational telemetry and metric explanations at `/admin/dashboard` (`GET /api/admin/crawls/*`, behind `adminGuard`) covering Job Discovery Health, heuristic careers outcomes, queues, workflows, and scheduler status; plus admin-only global settings at `/admin/settings` (`global_settings` scope) for toggling global scheduled crawling and viewing scheduler status.

### 4.1 Score Display Contract

For Job Discovery score rendering (cards, ranked list rows, and selected-job detail panels), the UI contract is:

- show `weighted_score` as the primary score indicator when `weighted_score_available=true`;
- show N/A for aggregate score when `weighted_score_available=false`;
- for each scored job card, show every per-preference entry from `preference_scores` as the pair `preference_key` + `score` (`0..5` when `score_available=true`, otherwise N/A);
- do not render `preference_guidance` or `preference_weight` in job cards;
- treat per-preference score entries as first-class explanation for ranking outcomes.

### 4.2 External-User Terminology Contract

Internal routes, TypeScript models, and API paths keep their existing technical names (`identities`, `crawls`, `dashboard`), while visible UI copy uses approachable language for external users:

| Internal / Technical Term | User-Facing UI Copy |
|---|---|
| Dashboard | Home |
| Identities / Curated Personas | Job Profiles |
| Identity slug | Profile Name *(auto-slugified behind the scenes)* |
| Start Crawl / Trigger Crawl | Find Jobs *(active: Finding Jobs…)* |
| Scheduled crawls | Automatic job search |
| Re-Rank Visible / Queue Score | Re-score Jobs / Re-score |
| Total Jobs Scraped | Jobs Analyzed |
| Top AI-Scored Jobs | Top Matches |

---

## 5. SSE Progress Handling

The \`ApiService\` provides methods to subscribe to SSE streams for real-time progress updates:
- \`streamCrawlProgress(identityId: string)\`: Listens for \`crawl-progress\` events.
- \`streamScoringProgress(identityId: string)\`: Listens for \`scoring-progress\` events.

Components use these streams to update progress bars and status indicators in the UI.

---

## 6. Observability

The production nginx image serves `GET /healthz` and a minimal Prometheus `/metrics` document on the internal container port and writes JSON access logs containing request method, URI, status, timing, and `X-Request-ID`. See `docs/observability/SPEC.md`.

## 6. Editing Guardrails

- **Type Safety**: Maintain consistency with the Go API models. Update \`models.ts\` when API contracts change.
- **Component Design**: Prefer small, reusable components in the \`shared\` folder.
- **State Management**: Use RxJS observables for reactive state management within services.
- **Styling**: Use Tailwind CSS utility classes where possible. Custom styles should be scoped to components.
- **Verification**: After making UI changes, run the Playwright verification workflow to ensure visual correctness.
