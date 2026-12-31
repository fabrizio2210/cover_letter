# Dashboard (Home & Shell) Feature Specification

This file owns frontend behavior for the authenticated application shell, the user-focused **Home** overview experience, and the first-login onboarding flow (Welcome Modal + Spotlight Tour).

## Scope
- `dashboard.component.ts/html/css` (authenticated shell)
- `dashboard-overview.component.ts/html/css` (Home overview)
- Onboarding service and overlay component (Welcome Modal + Spotlight Tour hosted within the authenticated shell)
- Route: `/dashboard`

## Responsibilities
- Render the authenticated shell: collapsible sidebar, slim top bar, toast outlet, onboarding overlay outlet, and child router outlet.
- Persist sidebar collapsed state locally in `localStorage`.
- Subscribe to `FeedbackService` and render shared toast feedback.
- Render the user-focused **Home** overview: state-aware Getting Started checklist, plain-English Search Status strip, 3 summary cards (**Job Profiles**, **Jobs Analyzed**, **Top Matches**), and clickable **Top Matches** cards.
- Coordinate the first-login Welcome Modal and 4-step cross-route Spotlight Tour, including per-user `localStorage` persistence and on-demand replay.

## Dependencies
- `src/js/coverletter-frontend/src/app/core/services/api.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/feedback.service.ts`
- `src/js/coverletter-frontend/src/app/core/services/job-alerts.service.ts`
- `src/js/coverletter-frontend/src/app/core/auth/auth.service.ts`

## Shell UX Rules
- `/dashboard` is the authenticated landing page labeled **Home**.
- Sidebar navigation is the authoritative navigation surface with softened labels:
  - Primary links: **Home** (`/dashboard`), **Job Discovery** (`/dashboard/job-discovery`), **Job Profiles** (`/dashboard/identities`).
  - Footer actions: **Settings** (`/dashboard/settings`), **Guided Tour** (replays the Spotlight Tour), and **Logout**.
- Top app bar displays the **current route's page title** (derived from active route, never hardcoded to `Dashboard`) and a **Guided Tour (`?`)** button.
- Do **not** render non-functional placeholder controls in the top bar (no fake `Global Search...` input, `Notifications` button, `History` button, or static breadcrumb).

## Home Overview UX Rules (`/dashboard`)
- **No operator/internal telemetry on Home**: Global Queue Backlog, Cumulative Discoveries by Workflow, raw `crawler_*` workflow IDs, and Last Completed Run per Workflow cards are excluded from `/dashboard` and owned by `/admin/settings`.
- **Getting Started Checklist** (state-aware):
  - Displays three steps with live completion indicators derived from real user state:
    1. **Create a Job Profile** — marked complete when the user has at least one `Identity` with at least one non-empty role; CTA navigates to `/dashboard/identities`.
    2. **Run your first job search** — marked complete when an active crawl exists or `Jobs Analyzed > 0`; CTA navigates to `/dashboard/job-discovery`.
    3. **Set up a job alert *(optional)*** — marked complete when the user has at least one saved alert (`JobAlertsService`); CTA navigates to `/dashboard/job-discovery`.
  - Auto-collapses or hides once steps 1 and 2 are complete, or when explicitly dismissed by the user (dismissal stored per user in `localStorage`).
  - Does not render until initial profile, search, alert, and active-crawl state has settled, so returning users never see a false flash of the checklist while the dashboard loads.
- **Search Status Strip**:
  - Displays a single plain-English status line scoped to the authenticated user's active runs (e.g., *"Finding and scoring jobs for `<profile name>`…"* when active, or *"Ready — last search completed `<timestamp>`"* when idle).
  - Provides a quick **Find Jobs** CTA navigating to `/dashboard/job-discovery` (or directly triggering/opening search for the active profile).
- **Summary Metric Strip (3 cards)**:
  - **Job Profiles**: total count of the user's configured profiles.
  - **Jobs Analyzed**: total jobs count (`getTotalJobsScrapedCount`).
  - **Top Matches**: high-fit AI-scored jobs count (`getTopScoredJobsCount`).
- **Top Matches Feed**:
  - Displays the user's top-scored opportunities with company avatar, title, company/location, tags, and AI Fit Score.
  - Each card is **clickable** and navigates directly to `/dashboard/job-discovery` with that job selected (preserving identity context when available).
  - When no profiles or no scored opportunities exist yet, renders a clear empty state with a CTA pointing to **Job Profiles** (if 0 profiles) or **Job Discovery** (if profiles exist but no jobs are scored yet).

## First-Login Onboarding UX (Welcome Modal + Spotlight Tour)
- **Trigger & Persistence**:
  - Tracked in browser `localStorage`, keyed per authenticated user (`JWT sub`) so multiple users sharing a browser do not suppress each other's onboarding (e.g., `onboarding.tourSeen:<sub_or_default>`).
  - On first authenticated entry into `/dashboard` when `tourSeen` is not set, open the **Welcome Modal**.
  - Closing, skipping, or finishing the Welcome Modal or Spotlight Tour marks `tourSeen` in `localStorage` so it does not auto-open on subsequent logins.
  - Users can replay the Spotlight Tour at any time via the **Guided Tour** button in the top bar or sidebar footer (replaying starts at Step 1 without needing to clear `localStorage`).
- **Welcome Modal**:
  - Concise 2-step value summary: (1) Create a Job Profile with target roles & AI preferences, (2) Click **Find Jobs** to search and rank matches automatically.
  - Actions: **Start Quick Tour** (launches Step 1 of the Spotlight Tour) and **Skip for now** (dismisses modal, marks `tourSeen`, leaves the Getting Started checklist visible on Home).
- **4-Step Interactive Spotlight Tour**:
  - Renders a dimmed backdrop with a visual cutout highlighting the target DOM element plus a positioned popover card with step counter (`1 of 4`), **Back**, **Next / Done**, and **Skip** controls.
  - Automatically navigates between routes and waits for the target anchor element to mount before positioning the spotlight:
    1. **Step 1 (Sidebar → Job Profiles link)**: *"Start here to tell us which job titles you want and what matters most to you (like remote work, tech stack, or company stage)."*
    2. **Step 2 (Auto-navigates to `/dashboard/identities` → `New Profile` button)**: *"Create a profile with your target roles (what we search for) and preferences with weights (how the AI scores every match from 0 to 5)."*
    3. **Step 3 (Sidebar → Job Discovery link)**: *"Once your profile is saved, head here to launch searches, filter by AI score, and set up email alerts."*
    4. **Step 4 (Auto-navigates to `/dashboard/job-discovery` → `Find Jobs` button)**: *"Pick your profile on the left and click **Find Jobs**. Searching and AI scoring run in the background—results appear automatically as they're ready."*
  - **Smart Finish**:
    - If the user has 0 Job Profiles when clicking **Done**, label the final button **Create My First Profile** and navigate to `/dashboard/identities`.
    - Otherwise label it **Done** and stay on `/dashboard/job-discovery`.
  - Keyboard accessibility: `Escape` dismisses the modal or tour; if the sidebar is collapsed during a sidebar-targeted step, temporarily expand or ensure the target nav item remains visible and highlightable.
