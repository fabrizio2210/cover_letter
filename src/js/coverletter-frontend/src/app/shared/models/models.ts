export interface Company {
  id: string;
  name: string;
  description?: string;
  ats_provider?: string;
  ats_slug?: string;
}

export interface Identity {
  id: string;
  identity: string;
  name?: string;
  description?: string;
  roles?: string[];
  preferences?: IdentityPreference[];
  scheduled_crawl_enabled?: boolean;
}

export interface CrawlerSchedulerTickSummary {
  status: string;
  scanned_databases: number;
  scanned_identities: number;
  enqueued: number;
  skipped_disabled: number;
  skipped_no_roles: number;
  skipped_already_running: number;
  skipped_already_queued: number;
  skipped_invalid: number;
  errors: number;
}

export interface CrawlerSchedulerStatus {
  scheduled_crawl_enabled: boolean;
  env_enabled: boolean | null;
  effective_enabled: boolean;
  env_override_active: boolean;
  scheduler_online: boolean;
  cron: string | null;
  running: boolean | null;
  heartbeat_at: Timestamp | null;
  next_tick_at: Timestamp | null;
  last_tick_at: Timestamp | null;
  last_tick_summary: CrawlerSchedulerTickSummary | null;
  queued_triggers: number;
  active_runs: number;
  updated_at: Timestamp | null;
}

export interface Timestamp {
  seconds: number;
  nanos: number;
}

export interface UserSettings {
  email: string;
  email_verified: boolean;
  email_verified_at?: Timestamp | null;
  created_at?: Timestamp | null;
  updated_at?: Timestamp | null;
}

export interface EmailVerificationCodeResponse {
  resend_after_seconds: number;
  expires_in_seconds: number;
  verification_pending: boolean;
}

export interface IdentityPreference {
  key: string;
  guidance?: string;
  weight: number;
  enabled: boolean;
}

export interface JobPreferenceScore {
  id: string;
  job_id: string;
  identity_id: string;
  preference_scores: PreferenceScore[];
  scoring_status?: string;
  weighted_score?: number;
  weighted_score_available?: boolean;
}

export interface PreferenceScore {
  preference_key: string;
  preference_guidance?: string;
  preference_weight?: number;
  score: number;
  score_available?: boolean;
  scored_at?: string | Timestamp;
}

export interface JobDescription {
  id: string;
  company_id?: string;
  company_name?: string;
  title: string;
  description: string;
  location: string;
  platform: string;
  external_job_id: string;
  source_url: string;
  is_open?: boolean;
  closed_at?: string | Timestamp;
  created_at?: string | Timestamp;
  updated_at?: string | Timestamp;
  company_info?: Company;
}

export interface JobDescriptionsQuery {
  page?: number;
  pageSize?: number;
  identityId?: string;
  companyId?: string;
  search?: string;
  scoreThreshold?: number;
  minPreferencesMet?: number;
  remoteOnly?: boolean;
  hideClosed?: boolean;
  sortBy?: 'score' | 'created_at' | 'updated_at' | 'title' | 'company';
  sortDir?: 'asc' | 'desc';
}

export interface PaginatedJobDescriptionsResponse {
  items: ScoredJobDescription[];
  page: number;
  page_size: number;
  total_count: number;
  total_pages: number;
  has_next_page: boolean;
  has_prev_page: boolean;
}

export interface ScoredJobDescription extends JobDescription {
  score?: JobPreferenceScore | null;
}

export interface CrawlProgress {
  run_id: string;
  workflow_run_id?: string;
  workflow_id?:
    | 'crawler_ycombinator'
    | 'crawler_hackernews'
    | 'enrichment_ats_enrichment'
    | 'crawler_ats_job_extraction'
    | 'crawler_4dayweek'
    | 'crawler_levelsfyi'
    | 'enrichment_retiring_jobs';
  identity_id: string;
  status: 'queued' | 'running' | 'completed' | 'failed' | 'rejected';
  workflow:
    | 'queued'
    | 'crawler_ycombinator'
    | 'crawler_hackernews'
    | 'enrichment_ats_enrichment'
    | 'crawler_ats_job_extraction'
    | 'crawler_4dayweek'
    | 'crawler_levelsfyi'
    | 'enrichment_retiring_jobs'
    | 'finalizing';
  message?: string;
  estimated_total: number;
  completed: number;
  percent: number;
  started_at?: string | Timestamp | null;
  updated_at?: string | Timestamp;
  finished_at?: string | Timestamp | null;
  reason?: string;
}

export interface ScoringProgress {
  run_id: string;
  identity_id: string;
  status: 'running' | 'completed' | 'failed';
  message?: string;
  estimated_total: number;
  completed: number;
  percent: number;
  started_at?: string | Timestamp | null;
  updated_at?: string | Timestamp;
  finished_at?: string | Timestamp | null;
  reason?: string;
}

export interface LastRunWorkflowStatsItem {
  workflow_id:
    | 'crawler_ycombinator'
    | 'crawler_hackernews'
    | 'crawler_ats_job_extraction'
    | 'crawler_4dayweek'
    | 'crawler_levelsfyi';
  discovered_jobs: number;
  discovered_companies: number;
}

export interface LastRunWorkflowStatsResponse {
  completed_at?: string | Timestamp | null;
  workflows: LastRunWorkflowStatsItem[];
}

export interface WorkflowCumulativeJobsItem {
  workflow_id:
    | 'crawler_ycombinator'
    | 'crawler_hackernews'
    | 'crawler_ats_job_extraction'
    | 'crawler_4dayweek'
    | 'crawler_levelsfyi';
  discovered_jobs_cumulative: number;
}

export interface WorkflowCumulativeJobsResponse {
  workflows: WorkflowCumulativeJobsItem[];
}

export interface ActiveWorkflowItem {
  workflow_id: string;
  status: 'queued' | 'running';
  message?: string;
}

export interface ActivityQueueDepth {
  crawler_trigger: number;
  crawler_ycombinator: number;
  crawler_hackernews: number;
  crawler_ats_job_extraction: number;
  crawler_levelsfyi: number;
  crawler_4dayweek: number;
  crawler_enrichment_ats: number;
  job_scoring: number;
}

export interface ActivitySummaryResponse {
  identity_id: string;
  active_workflows: ActiveWorkflowItem[];
  global_queue_depth: ActivityQueueDepth;
}

export interface HeuristicCareersOutcomes {
  ats_found: number;
  non_ats_careers_found: number;
  js_shell: number;
  not_found: number;
  terminal_failure: number;
}

export interface HeuristicMissingVendor {
  vendor: string;
  count: number;
  non_ats: number;
  other: number;
}

export interface HeuristicSupportedATS {
  vendor: string;
  count: number;
}

export interface HeuristicCareersSummaryResponse {
  tracked_companies: number;
  vendor_hinted_companies: number;
  outcomes: HeuristicCareersOutcomes;
  top_missing_vendors: HeuristicMissingVendor[];
  supported_ats: HeuristicSupportedATS[];
}

export interface JobAlertFilter {
  identity_id: string;
  company_id: string;
  search: string;
  score_threshold: number;
  min_preferences_met: number;
  remote_only: boolean;
  hide_closed: boolean;
}

export interface JobAlert {
  id: string;
  name: string;
  filter: JobAlertFilter;
  cadence: 'daily' | 'weekly';
  enabled: boolean;
  tracked_job_count: number;
  last_checked_at?: string | Timestamp | null;
  last_notified_at?: string | Timestamp | null;
  next_run_at?: string | Timestamp | null;
  created_at?: string | Timestamp | null;
  updated_at?: string | Timestamp | null;
}

export interface CreateJobAlertRequest {
  name: string;
  filter: JobAlertFilter;
  cadence: 'daily' | 'weekly';
}

export interface UpdateJobAlertRequest {
  name?: string;
  cadence?: 'daily' | 'weekly';
  enabled?: boolean;
  filter?: JobAlertFilter;
}

export interface FeedbackMessage {
  message: string;
  isError: boolean;
}

export interface JobUpdateEvent {
  job_id: string;
  workflow_id?: string;
  workflow_run_id?: string;
  emitted_at?: string | Timestamp | null;
}

export interface AuthConfigResponse {
  password_login_enabled: boolean;
}

export interface AuthOTPRequest {
  email: string;
}

export interface AuthOTPRequestResponse {
  resend_after_seconds: number;
  expires_in_seconds: number;
}

export interface AuthOTPVerifyCodeRequest {
  email: string;
  code: string;
}

export interface AuthOTPVerifyLinkRequest {
  token: string;
}

export interface PasswordLoginRequest {
  email: string;
  password: string;
}

export interface AuthTokenResponse {
  token: string;
}
