import { AfterViewChecked, Component, ElementRef, HostListener, OnDestroy, OnInit, ViewChild, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { ActivatedRoute, Router } from '@angular/router';
import { Subscription, Subject, forkJoin } from 'rxjs';
import { debounceTime, distinctUntilChanged, tap } from 'rxjs/operators';

import { ApiService } from '../../core/services/api.service';
import { FeedbackService } from '../../core/services/feedback.service';
import { IdentityContextService } from '../../core/services/identity-context.service';
import { CrawlProgress, Identity, JobPreferenceScore, JobUpdateEvent, PreferenceScore, ScoredJobDescription, ScoringProgress, JobAlertFilter } from '../../shared/models/models';
import { getCrawlSnapshotKey, getCrawlStatusRank, getWorkflowLabel } from '../../shared/utils/workflow-utils';
import { JobDiscoveryAlertsComponent } from './job-discovery-alerts.component';

type ProgressSource = 'crawl' | 'scoring';

interface ActiveProgressSnapshot {
  source: ProgressSource;
  run_id: string;
  identity_id: string;
  status: string;
  message?: string;
  estimated_total: number;
  completed: number;
  percent: number;
}

@Component({
  selector: 'app-job-discovery',
  standalone: true,
  imports: [CommonModule, FormsModule, JobDiscoveryAlertsComponent],
  templateUrl: './job-discovery.component.html',
  styleUrls: ['./job-discovery.component.css', './job-discovery.component.mobile.css']
})
export class JobDiscoveryComponent implements OnInit, OnDestroy, AfterViewChecked {
  private api = inject(ApiService);
  private feedbackService = inject(FeedbackService);
  private identityContext = inject(IdentityContextService);
  private router = inject(Router);
  private route = inject(ActivatedRoute);
  private host = inject<ElementRef<HTMLElement>>(ElementRef);

  rawJobs: ScoredJobDescription[] = [];
  jobScores: JobPreferenceScore[] = [];
  jobs: ScoredJobDescription[] = [];
  identities: Identity[] = [];
  hiddenJobIds = new Set<string>();
  selectedJobId = '';

  page = 1;
  pageSize = 25;
  totalCount = 0;
  totalPages = 0;
  hasNextPage = false;
  hasPrevPage = false;

  loading = false;
  reranking = false;
  triggeringCrawl = false;

  selectedIdentityId = '';
  private routeIdentityId = '';
  private routeJobId = '';
  private lastRouteJobId = '';
  filtersOpen = false;
  detailsOpen = false;
  private lockedScroller: HTMLElement | null = null;
  selectedCompanyId = '';
  selectedCompanyName = '';
  searchQuery = '';
  scoreThreshold = 0.0;
  minPreferencesMet = 0;
  readonly scorePresetValues = [0, 1, 2, 3, 4, 5];
  remoteOnly = false;
  hideClosed = false;
  private searchQueryInput$ = new Subject<string>();
  private crawlStreamSubscription?: Subscription;
  private scoringStreamSubscription?: Subscription;
  private jobUpdateStreamSubscription?: Subscription;
  private searchDebounceSubscription?: Subscription;
  private pendingViewCheckedStart: number | null = null;
  private crawlSnapshotsByKey = new Map<string, CrawlProgress>();
  private scoringSnapshotsByIdentity = new Map<string, ScoringProgress>();
  private completedProgressEvents = new Set<string>();
  private checkedJobIds = new Set<string>();

  @ViewChild('companyDetailsPanel') private companyDetailsPanel?: ElementRef<HTMLElement>;
  @ViewChild('selectedOpportunitySection') private selectedOpportunitySection?: ElementRef<HTMLElement>;

  ngOnInit(): void {
    this.searchDebounceSubscription = this.searchQueryInput$
      .pipe(debounceTime(250), distinctUntilChanged())
      .subscribe(() => {
        this.updateRouteQuery({ page: 1, search: this.searchQuery || null });
      });

    this.route.queryParamMap.subscribe((params) => {
      this.selectedCompanyId = params.get('companyId') || '';
      this.selectedCompanyName = params.get('companyName') || '';
      this.searchQuery = params.get('search') || '';

      const page = Number.parseInt(params.get('page') || '', 10);
      this.page = Number.isFinite(page) && page > 0 ? page : 1;

      const pageSize = Number.parseInt(params.get('page_size') || '', 10);
      this.pageSize = [10, 25, 50].includes(pageSize) ? pageSize : 25;

      const scoreThreshold = Number.parseFloat(params.get('score_threshold') || '0');
      this.scoreThreshold = Number.isFinite(scoreThreshold) ? Math.max(0, Math.min(5, scoreThreshold)) : 0;

      const minPreferencesMet = Number.parseInt(params.get('min_preferences_met') || '', 10);
      this.minPreferencesMet = Number.isFinite(minPreferencesMet) && minPreferencesMet > 0 ? minPreferencesMet : 0;

      this.remoteOnly = params.get('remote_only') === 'true';

      this.hideClosed = params.get('hide_closed') === 'true';

      this.routeIdentityId = (params.get('identityId') || '').trim();
      const sharedIdentityId = this.identityContext.getSelectedIdentityId();
      this.selectedIdentityId = this.routeIdentityId || sharedIdentityId;

      const jobId = (params.get('jobId') || '').trim();
      const jobIdChanged = jobId !== this.lastRouteJobId;
      this.routeJobId = jobId;
      this.lastRouteJobId = jobId;
      if (jobId) {
        this.selectedJobId = jobId;
        if (jobIdChanged) {
          this.detailsOpen = true;
        }
      } else if (jobIdChanged) {
        this.detailsOpen = false;
      }
      this.updateBackgroundScrollLock();

      if (this.routeIdentityId && this.routeIdentityId !== sharedIdentityId) {
        this.identityContext.setSelectedIdentityId(this.routeIdentityId);
      }

      this.loadData();
    });

    this.subscribeToCrawlProgress();
    this.subscribeToScoringProgress();
    this.subscribeToJobUpdates();
  }

  ngAfterViewChecked(): void {
    if (this.pendingViewCheckedStart === null) {
      return;
    }
    const now = typeof performance !== 'undefined' ? performance.now() : Date.now();
    const elapsed = (now - this.pendingViewCheckedStart).toFixed(1);
    this.pendingViewCheckedStart = null;
    console.debug(`[jobs-perf] view checked after load elapsed=${elapsed}ms ${JSON.stringify({ filteredJobs: this.filteredJobs.length })}`);
  }

  ngOnDestroy(): void {
    this.crawlStreamSubscription?.unsubscribe();
    this.scoringStreamSubscription?.unsubscribe();
    this.jobUpdateStreamSubscription?.unsubscribe();
    this.searchDebounceSubscription?.unsubscribe();
    this.releaseBackgroundScrollLock();
  }

  @HostListener('document:keydown.escape')
  onEscapeKey(): void {
    if (this.detailsOpen) {
      this.closeDetails();
      return;
    }
    if (this.filtersOpen) {
      this.closeFilters();
    }
  }

  @HostListener('window:resize')
  onViewportResize(): void {
    if (!this.isCompactViewport()) {
      this.filtersOpen = false;
      this.detailsOpen = false;
    }
    this.updateBackgroundScrollLock();
  }

  get activeFilterCount(): number {
    let count = 0;
    if (this.scoreThreshold > 0) {
      count += 1;
    }
    if (this.minPreferencesMet > 0) {
      count += 1;
    }
    if (this.remoteOnly) {
      count += 1;
    }
    if (this.hideClosed) {
      count += 1;
    }
    if (this.selectedCompanyId) {
      count += 1;
    }
    return count;
  }

  openFilters(): void {
    this.filtersOpen = true;
    this.updateBackgroundScrollLock();
  }

  closeFilters(): void {
    this.filtersOpen = false;
    this.updateBackgroundScrollLock();
  }

  resetFilters(): void {
    this.scoreThreshold = 0;
    this.minPreferencesMet = 0;
    this.remoteOnly = false;
    this.hideClosed = false;
    this.selectedCompanyId = '';
    this.selectedCompanyName = '';
    this.closeDetails();
    this.updateRouteQuery({
      page: 1,
      score_threshold: null,
      min_preferences_met: null,
      remote_only: null,
      hide_closed: null,
      companyId: null,
      companyName: null,
    });
  }

  closeDetails(): void {
    this.detailsOpen = false;
    this.updateBackgroundScrollLock();
  }

  loadData(): void {
    const loadStart = typeof performance !== 'undefined' ? performance.now() : Date.now();
    const elapsedMs = (): string => {
      const now = typeof performance !== 'undefined' ? performance.now() : Date.now();
      return (now - loadStart).toFixed(1);
    };
    const logPerf = (stage: string, details?: Record<string, unknown>): void => {
      const suffix = details ? ` ${JSON.stringify(details)}` : '';
      console.debug(`[jobs-perf] ${stage} elapsed=${elapsedMs()}ms${suffix}`);
    };

    this.loading = true;

    const jobsQuery = {
      page: this.page,
      pageSize: this.pageSize,
      identityId: this.selectedIdentityId || undefined,
      companyId: this.selectedCompanyId || undefined,
      search: this.searchQuery.trim() || undefined,
      scoreThreshold: this.scoreThreshold,
      minPreferencesMet: this.minPreferencesMet > 0 ? this.minPreferencesMet : undefined,
      remoteOnly: this.remoteOnly,
      hideClosed: this.hideClosed,
      sortBy: 'score' as const,
      sortDir: 'desc' as const,
    };
    logPerf('loadData start', {
      page: this.page,
      pageSize: this.pageSize,
      identityId: this.selectedIdentityId,
      search: this.searchQuery,
      scoreThreshold: this.scoreThreshold,
      minPreferencesMet: this.minPreferencesMet,
      remoteOnly: this.remoteOnly,
      hideClosed: this.hideClosed,
    });

    forkJoin({
      jobs: this.api.getJobDescriptions(jobsQuery).pipe(tap((jobs) => logPerf('http job-descriptions done', {
        items: jobs?.items?.length,
        totalCount: jobs?.total_count,
        totalPages: jobs?.total_pages,
        pageSize: jobs?.page_size,
        embeddedScores: (jobs?.items || []).filter((job) => !!job.score).length,
      }))),
      identities: this.api.getIdentities().pipe(tap((identities) => logPerf('http identities done', { identities: identities?.length }))),
      activeCrawls: this.api.getActiveCrawls().pipe(tap((activeCrawls) => logPerf('http active crawls done', { activeCrawls: activeCrawls?.length }))),
      activeScoring: this.api.getActiveScoring().pipe(tap((activeScoring) => logPerf('http active scoring done', { activeScoring: activeScoring?.length }))),
    }).subscribe({
      next: ({ jobs, identities, activeCrawls, activeScoring }) => {
        const rawJobs = jobs?.items || [];
        logPerf('forkJoin next start', {
          rawJobs: rawJobs.length,
          embeddedScores: rawJobs.filter((job) => !!job.score).length,
          identities: identities?.length || 0,
        });
        this.rawJobs = rawJobs;
        this.totalCount = jobs?.total_count || 0;
        this.totalPages = jobs?.total_pages || 0;
        this.hasNextPage = !!jobs?.has_next_page;
        this.hasPrevPage = !!jobs?.has_prev_page;
        this.page = jobs?.page || this.page;
        this.pageSize = jobs?.page_size || this.pageSize;
        this.jobScores = rawJobs
          .map((job) => job.score)
          .filter((score): score is JobPreferenceScore => !!score);
        this.identities = identities || [];
        this.setCrawlSnapshots(activeCrawls || []);
        this.setScoringSnapshots(activeScoring || []);

        const availableIdentityIds = this.identities.map((identity) => identity.id).filter(Boolean);
        const resolvedIdentityId = this.identityContext.ensureValidIdentityId(availableIdentityIds, this.selectedIdentityId);
        this.selectedIdentityId = resolvedIdentityId;
        if (this.routeIdentityId !== resolvedIdentityId) {
          this.updateIdentityQueryParam(resolvedIdentityId);
        }

        this.applyScoresToJobs();
        logPerf('applyScoresToJobs done', { scoredJobs: this.jobs.length });
        this.checkDisplayedJobs();
        logPerf('checkDisplayedJobs done');

        this.loading = false;
        logPerf('loadData state ready', { filteredJobs: this.filteredJobs.length });
        this.pendingViewCheckedStart = loadStart;
      },
      error: () => {
        logPerf('loadData error');
        this.loading = false;
        this.feedbackService.showFeedback('Failed to load Job Discovery data.', true);
      }
    });
  }

  get filteredJobs(): ScoredJobDescription[] {
    return this.jobs.filter((job) => !this.hiddenJobIds.has(job.id));
  }

  get pageNumbers(): number[] {
    if (this.totalPages <= 1) {
      return this.totalPages === 1 ? [1] : [];
    }

    const windowSize = 5;
    const start = Math.max(1, this.page - Math.floor(windowSize / 2));
    const end = Math.min(this.totalPages, start + windowSize - 1);
    const normalizedStart = Math.max(1, end-windowSize+1);
    const pages: number[] = [];
    for (let i = normalizedStart; i <= end; i += 1) {
      pages.push(i);
    }
    return pages;
  }

  get pageRangeStart(): number {
    if (this.totalCount === 0) {
      return 0;
    }
    return (this.page - 1) * this.pageSize + 1;
  }

  get pageRangeEnd(): number {
    return Math.min(this.totalCount, this.page * this.pageSize);
  }

  get activeCompanyLabel(): string {
    if (!this.selectedCompanyId) {
      return '';
    }

    const matchingJob = this.jobs.find((job) => this.getJobCompanyId(job) === this.selectedCompanyId);
    return this.selectedCompanyName || matchingJob?.company_info?.name || matchingJob?.company_name || 'Selected company';
  }

  get maxPreferencesMet(): number {
    const selectedIdentity = this.identities.find((identity) => identity.id === this.selectedIdentityId);
    if (selectedIdentity?.preferences?.length) {
      const enabledCount = selectedIdentity.preferences.filter((preference) => preference.enabled).length;
      if (enabledCount > 0) {
        return enabledCount;
      }
    }

    return this.jobScores.reduce(
      (max, score) => Math.max(max, score.preference_scores?.length || 0),
      0,
    );
  }

  get activeAlertFilter(): JobAlertFilter {
    return {
      identity_id: (this.selectedIdentityId || '').trim(),
      company_id: (this.selectedCompanyId || '').trim(),
      search: (this.searchQuery || '').trim(),
      score_threshold: Number(this.scoreThreshold) || 0,
      min_preferences_met: Math.max(0, Number(this.minPreferencesMet) || 0),
      remote_only: !!this.remoteOnly,
      hide_closed: !!this.hideClosed,
    };
  }

  applyAlertFilter(filter: JobAlertFilter): void {
    this.selectedIdentityId = filter.identity_id;
    this.identityContext.setSelectedIdentityId(filter.identity_id);
    this.checkedJobIds.clear();
    this.closeDetails();
    this.updateRouteQuery({
      identityId: filter.identity_id || null,
      companyId: filter.company_id || null,
      companyName: null,
      search: filter.search || null,
      score_threshold: filter.score_threshold || null,
      min_preferences_met: filter.min_preferences_met > 0 ? filter.min_preferences_met : null,
      remote_only: filter.remote_only ? 'true' : null,
      hide_closed: filter.hide_closed ? 'true' : null,
      page: 1,
    });
  }

  get minPreferencesPresetValues(): number[] {
    const max = this.maxPreferencesMet;
    if (max <= 0) {
      return [0];
    }
    if (max <= 8) {
      return Array.from({ length: max + 1 }, (_, index) => index);
    }

    const values = new Set<number>([0]);
    const step = Math.max(1, Math.ceil(max / 6));
    for (let value = step; value < max; value += step) {
      values.add(value);
    }
    values.add(max);
    return Array.from(values);
  }

  get minPreferencesMetLabel(): string {
    return this.minPreferencesMet > 0 ? `>= ${this.minPreferencesMet}` : 'Any';
  }

  get identityScopedJobsCount(): number {
    return this.jobs.filter((job) => this.matchesIdentity()).length;
  }

  get selectedJob(): ScoredJobDescription | null {
    if (!this.selectedJobId) {
      return this.filteredJobs[0] || null;
    }
    return this.filteredJobs.find((job) => job.id === this.selectedJobId) || this.filteredJobs[0] || null;
  }

  get selectedCompanyDisplayName(): string {
    const selected = this.selectedJob;
    if (!selected) {
      return 'Select a job';
    }
    return selected.company_info?.name || selected.company_name || 'Unknown company';
  }

  get selectedCompanyDescription(): string {
    const selected = this.selectedJob;
    return selected?.company_info?.description || 'No company description available for this job yet.';
  }

  get selectedCompanyOpenPositions(): number {
    const selected = this.selectedJob;
    if (!selected) {
      return 0;
    }

    const selectedCompanyId = this.getJobCompanyId(selected);
    if (selectedCompanyId) {
      return this.filteredJobs.filter((job) => this.getJobCompanyId(job) === selectedCompanyId).length;
    }

    const selectedCompanyName = (selected.company_info?.name || selected.company_name || '').trim().toLowerCase();
    if (!selectedCompanyName) {
      return 0;
    }

    return this.filteredJobs.filter((job) => {
      const companyName = (job.company_info?.name || job.company_name || '').trim().toLowerCase();
      return companyName === selectedCompanyName;
    }).length;
  }

  get activeIdentityName(): string {
    const identity = this.identities.find((candidate) => candidate.id === this.selectedIdentityId);
    if (!identity) {
      return 'No Job Profile selected';
    }
    return identity.name || identity.identity || 'Job Profile';
  }

  get selectedIdentityScoringActive(): boolean {
    return this.selectedIdentityScoringProgress?.status === 'running';
  }

  get selectedIdentityHasActiveProgress(): boolean {
    return this.selectedIdentityHasActiveCrawl || this.selectedIdentityScoringActive;
  }

  get searchStatusLabel(): string {
    return this.selectedIdentityHasActiveProgress ? 'Active' : 'Ready';
  }

  get selectedIdentityCrawlProgress(): CrawlProgress | null {
    const progress = this.pickMostRelevantCrawl(this.getBlockingCrawlSnapshotsForIdentity(this.selectedIdentityId));
    if (!progress) {
      return null;
    }
    // Ensure completed and percent are properly initialized
    return {
      ...progress,
      completed: progress.completed ?? 0,
      percent: progress.percent ?? 0,
      estimated_total: progress.estimated_total ?? 0,
    };
  }

  get selectedIdentityScoringProgress(): ScoringProgress | null {
    const progress = this.scoringSnapshotsByIdentity.get(this.selectedIdentityId);
    if (!progress) {
      return null;
    }
    return {
      ...progress,
      completed: progress.completed ?? 0,
      percent: progress.percent ?? 0,
      estimated_total: progress.estimated_total ?? 0,
    };
  }

  get selectedIdentityActiveProgress(): ActiveProgressSnapshot | null {
    const crawl = this.selectedIdentityCrawlProgress;
    const scoring = this.selectedIdentityScoringProgress;

    if (crawl && this.isActiveProgressStatus(crawl.status)) {
      return this.toActiveProgressSnapshot('crawl', crawl);
    }

    if (scoring && this.isActiveProgressStatus(scoring.status)) {
      return this.toActiveProgressSnapshot('scoring', scoring);
    }

    if (crawl) {
      return this.toActiveProgressSnapshot('crawl', crawl);
    }

    if (scoring) {
      return this.toActiveProgressSnapshot('scoring', scoring);
    }

    return null;
  }

  get selectedIdentityHasActiveCrawl(): boolean {
    const progress = this.selectedIdentityCrawlProgress;
    return progress?.status === 'queued' || progress?.status === 'running';
  }

  isActiveProgressStatus(status: string): boolean {
    return status === 'queued' || status === 'running';
  }

  getProgressPhaseLabel(progress: ActiveProgressSnapshot): string {
    if (progress.source === 'crawl') {
      return getWorkflowLabel(this.selectedIdentityCrawlProgress?.workflow_id || this.selectedIdentityCrawlProgress?.workflow);
    }
    return 'AI scoring';
  }

  getProgressSourceLabel(progress: ActiveProgressSnapshot): string {
    return progress.source === 'crawl' ? 'Crawl' : 'Scoring';
  }

  get crawlActionLabel(): string {
    if (this.triggeringCrawl || this.selectedIdentityHasActiveCrawl) {
      return 'Finding Jobs…';
    }
    return 'Find Jobs';
  }

  triggerCrawl(): void {
    if (!this.selectedIdentityId) {
      this.feedbackService.showFeedback('Select a Job Profile before finding jobs.', true);
      return;
    }

    if (this.selectedIdentityHasActiveCrawl) {
      this.feedbackService.showFeedback(`A job search is already active for ${this.activeIdentityName}.`, true);
      return;
    }

    this.triggeringCrawl = true;
    this.api.triggerCrawl(this.selectedIdentityId).subscribe({
      next: ({ identity_id, run_id }) => {
        this.triggeringCrawl = false;
        const queuedProgress: CrawlProgress = {
          run_id,
          identity_id,
          status: 'queued',
          workflow: 'queued',
          message: 'Waiting for worker pickup',
          estimated_total: 4,
          completed: 0,
          percent: 0,
          started_at: null,
          updated_at: {
            seconds: Math.floor(Date.now() / 1000),
            nanos: 0,
          },
          finished_at: null,
          reason: '',
        };
        this.crawlSnapshotsByKey.set(getCrawlSnapshotKey(queuedProgress), queuedProgress);
        this.feedbackService.showFeedback(`Job search started for ${this.activeIdentityName}.`);
      },
      error: (error) => {
        this.triggeringCrawl = false;
        const apiMessage = error?.error?.error || 'Failed to start job search.';
        this.feedbackService.showFeedback(apiMessage, true);
      },
    });
  }

  getCrawlPhaseLabel(progress: CrawlProgress | null): string {
    return getWorkflowLabel(progress?.workflow_id || progress?.workflow);
  }

  rerankVisibleJobs(): void {
    if (!this.selectedIdentityId) {
      this.feedbackService.showFeedback('Select a Job Profile before re-scoring.', true);
      return;
    }

    const jobsToScore = this.filteredJobs.slice(0, 20);
    if (jobsToScore.length === 0) {
      this.feedbackService.showFeedback('No visible jobs to re-score.', true);
      return;
    }

    this.reranking = true;
    let completed = 0;
    let failed = 0;

    jobsToScore.forEach((job) => {
      this.api.scoreJobDescription(job.id, this.selectedIdentityId).subscribe({
        next: () => {
          completed += 1;
          if (completed + failed === jobsToScore.length) {
            this.finishRerank(completed, failed);
          }
        },
        error: () => {
          failed += 1;
          if (completed + failed === jobsToScore.length) {
            this.finishRerank(completed, failed);
          }
        }
      });
    });
  }

  rerankSingleJob(job: ScoredJobDescription): void {
    if (!this.selectedIdentityId) {
      this.feedbackService.showFeedback('Select a Job Profile before re-scoring.', true);
      return;
    }

    this.api.scoreJobDescription(job.id, this.selectedIdentityId).subscribe({
      next: () => this.feedbackService.showFeedback(`Re-scoring queued for ${job.title}.`),
      error: () => this.feedbackService.showFeedback(`Failed to queue re-scoring for ${job.title}.`, true)
    });
  }

  markAsNotInterested(job: ScoredJobDescription): void {
    const wasSelected = this.selectedJob?.id === job.id;
    this.hiddenJobIds.add(job.id);

    if (this.selectedJobId === job.id) {
      const replacement = this.filteredJobs.find((candidate) => candidate.id !== job.id);
      this.selectedJobId = replacement?.id || '';
    }

    if (wasSelected) {
      this.closeDetails();
    }

    this.feedbackService.showFeedback(`Hidden ${job.title} from this view.`);
  }

  selectJob(job: ScoredJobDescription): void {
    this.selectedJobId = job.id;
    this.filtersOpen = false;
    this.detailsOpen = true;
    this.updateBackgroundScrollLock();
    if (this.isCompactViewport()) {
      requestAnimationFrame(() => {
        this.companyDetailsPanel?.nativeElement.scrollTo({ top: 0, behavior: 'auto' });
      });
      return;
    }
    this.focusSelectedOpportunity();
  }

  goToJobProfiles(event?: Event): void {
    event?.preventDefault();
    void this.router.navigate(['/dashboard/identities']);
  }

  isSelectedJob(job: ScoredJobDescription): boolean {
    return this.selectedJob?.id === job.id;
  }

  renderJobDescription(description?: string): string {
    const rawDescription = (description || '').trim();
    if (!rawDescription) {
      return 'No job description available for this role yet.';
    }

    const decoded = this.decodeHtmlEntities(rawDescription);

    if (this.looksLikeHtml(decoded)) {
      return decoded;
    }

    return this.escapeHtml(decoded).replace(/\n/g, '<br>');
  }

  getExternalSourceUrl(job?: ScoredJobDescription | null): string | null {
    const candidate = (job?.source_url || '').trim();
    if (!candidate) {
      return null;
    }

    try {
      const parsedUrl = new URL(candidate);
      if (parsedUrl.protocol !== 'http:' && parsedUrl.protocol !== 'https:') {
        return null;
      }
      return parsedUrl.toString();
    } catch {
      return null;
    }
  }

  formatScore(score?: number): string {
    return (score ?? 0).toFixed(1);
  }

  formatWeightedScore(score?: JobPreferenceScore | null): string {
    if (!score || score.weighted_score_available === false) {
      return 'N/A';
    }
    if (typeof score.weighted_score !== 'number' || Number.isNaN(score.weighted_score)) {
      return 'N/A';
    }
    return score.weighted_score.toFixed(1);
  }

  isClosed(job?: ScoredJobDescription | null): boolean {
    return job?.is_open === false;
  }

  formatClosedAt(job?: ScoredJobDescription | null): string {
    const closedAt = job?.closed_at;
    if (!closedAt) {
      return '';
    }

    if (typeof closedAt === 'string') {
      const parsed = new Date(closedAt);
      return Number.isNaN(parsed.getTime()) ? '' : parsed.toLocaleDateString();
    }

    if (closedAt.seconds) {
      return new Date(closedAt.seconds * 1000).toLocaleDateString();
    }

    return '';
  }

  formatPreferenceScore(preferenceScore?: PreferenceScore | null): string {
    if (!preferenceScore || preferenceScore.score_available === false) {
      return 'N/A';
    }

    if (typeof preferenceScore.score !== 'number' || Number.isNaN(preferenceScore.score)) {
      return 'N/A';
    }

    return `${Math.round(preferenceScore.score)}`;
  }

  getPreferenceScores(score?: JobPreferenceScore | null): PreferenceScore[] {
    return score?.preference_scores || [];
  }

  getMetPreferencesCount(score?: JobPreferenceScore | null): number {
    return this.getPreferenceScores(score).filter((preference) => preference.score_available !== false).length;
  }

  getTotalPreferencesCount(score?: JobPreferenceScore | null): number {
    return this.getPreferenceScores(score).length;
  }

  formatPreferencesMet(score?: JobPreferenceScore | null): string {
    const total = this.getTotalPreferencesCount(score);
    if (total === 0) {
      return '';
    }
    return `${this.getMetPreferencesCount(score)}/${total} prefs`;
  }

  setScorePreset(value: number): void {
    this.scoreThreshold = value;
    this.closeDetails();
    this.updateRouteQuery({ page: 1, score_threshold: this.scoreThreshold || null });
  }

  updateScoreThreshold(value: number | string): void {
    const parsed = typeof value === 'string' ? parseFloat(value) : value;
    if (Number.isNaN(parsed)) {
      return;
    }
    this.scoreThreshold = Math.max(0, Math.min(5, parsed));
    this.closeDetails();
    this.updateRouteQuery({ page: 1, score_threshold: this.scoreThreshold || null });
  }

  updateMinPreferencesMet(value: number | string): void {
    const parsed = typeof value === 'string' ? Number.parseInt(value, 10) : value;
    if (!Number.isFinite(parsed)) {
      return;
    }
    const max = this.maxPreferencesMet;
    this.minPreferencesMet = max > 0
      ? Math.max(0, Math.min(max, Math.floor(parsed)))
      : Math.max(0, Math.floor(parsed));
    this.closeDetails();
    this.updateRouteQuery({
      page: 1,
      min_preferences_met: this.minPreferencesMet > 0 ? this.minPreferencesMet : null,
    });
  }

  setMinPreferencesMetPreset(value: number): void {
    this.updateMinPreferencesMet(value);
  }

  onRemoteOnlyChange(enabled: boolean): void {
    this.remoteOnly = !!enabled;
    this.closeDetails();
    this.updateRouteQuery({ page: 1, remote_only: this.remoteOnly ? 'true' : null });
  }

  onHideClosedChange(enabled: boolean): void {
    this.hideClosed = !!enabled;
    this.closeDetails();
    this.updateRouteQuery({ page: 1, hide_closed: this.hideClosed ? 'true' : null });
  }

  onSearchQueryChange(value: string): void {
    this.searchQuery = value;
    this.closeDetails();
    this.searchQueryInput$.next(value.trim());
  }

  onPageSizeChange(value: number | string): void {
    const parsed = typeof value === 'string' ? parseInt(value, 10) : value;
    if (!Number.isFinite(parsed) || ![10, 25, 50].includes(parsed)) {
      return;
    }

    this.pageSize = parsed;
    this.closeDetails();
    this.updateRouteQuery({ page: 1, page_size: String(parsed) });
  }

  goToPage(targetPage: number): void {
    if (!Number.isFinite(targetPage) || targetPage < 1) {
      return;
    }

    if (this.totalPages > 0 && targetPage > this.totalPages) {
      return;
    }

    if (targetPage === this.page) {
      return;
    }

    this.closeDetails();
    this.updateRouteQuery({ page: targetPage });
  }

  clearCompanyFilter(): void {
    this.closeDetails();
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams: {
        companyId: null,
        companyName: null
      },
      queryParamsHandling: 'merge'
    });
  }

  onIdentityChange(identityId: string): void {
    const normalizedIdentityId = (identityId || '').trim();
    this.selectedIdentityId = normalizedIdentityId;
    this.identityContext.setSelectedIdentityId(normalizedIdentityId);
    this.checkedJobIds.clear();
    this.minPreferencesMet = 0;
    this.closeDetails();
    this.updateRouteQuery({
      identityId: normalizedIdentityId || null,
      min_preferences_met: null,
      page: 1,
    });
  }

  private matchesCompany(job: ScoredJobDescription): boolean {
    if (!this.selectedCompanyId) {
      return true;
    }

    return this.getJobCompanyId(job) === this.selectedCompanyId;
  }

  private matchesIdentity(): boolean {
    // Scores are scoped to the selected identity; unscored jobs remain visible.
    return true;
  }

  private matchesSearch(job: ScoredJobDescription): boolean {
    if (!this.searchQuery.trim()) {
      return true;
    }

    const q = this.searchQuery.trim().toLowerCase();
    const title = (job.title || '').toLowerCase();
    const company = (job.company_info?.name || job.company_name || '').toLowerCase();
    const description = (job.description || '').toLowerCase();

    return title.includes(q) || company.includes(q) || description.includes(q);
  }

  private isRemote(location?: string): boolean {
    if (!location) {
      return false;
    }
    const normalized = location.toLowerCase();
    return normalized.includes('remote') || normalized.includes('worldwide') || normalized.includes('anywhere');
  }

  private decodeHtmlEntities(value: string): string {
    if (typeof document === 'undefined') {
      return value;
    }

    const textarea = document.createElement('textarea');
    textarea.innerHTML = value;
    return textarea.value;
  }

  private looksLikeHtml(value: string): boolean {
    return /<\/?[a-z][\s\S]*>/i.test(value);
  }

  private escapeHtml(value: string): string {
    return value
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/\"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  private focusSelectedOpportunity(): void {
    requestAnimationFrame(() => {
      const panel = this.companyDetailsPanel?.nativeElement;
      const selectedOpportunity = this.selectedOpportunitySection?.nativeElement;

      if (!panel || !selectedOpportunity) {
        return;
      }

      panel.scrollTo({
        top: Math.max(selectedOpportunity.offsetTop - 8, 0),
        behavior: 'smooth'
      });
    });
  }

  private isCompactViewport(): boolean {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return false;
    }
    return window.matchMedia('(max-width: 1199px)').matches;
  }

  private updateBackgroundScrollLock(): void {
    const shouldLock = this.isCompactViewport() && (this.filtersOpen || this.detailsOpen);
    if (!shouldLock) {
      this.releaseBackgroundScrollLock();
      return;
    }
    if (this.lockedScroller) {
      return;
    }
    const hostElement = this.host.nativeElement as HTMLElement;
    const scroller = hostElement.closest('.page-content') as HTMLElement | null;
    if (!scroller) {
      return;
    }
    this.lockedScroller = scroller;
    scroller.style.overflow = 'hidden';
  }

  private releaseBackgroundScrollLock(): void {
    if (!this.lockedScroller) {
      return;
    }
    this.lockedScroller.style.overflow = '';
    this.lockedScroller = null;
  }

  private getJobCompanyId(job: ScoredJobDescription): string {
    return job.company_info?.id || job.company_id || '';
  }

  private getScoreValue(job: ScoredJobDescription): number {
    return Number(job.score?.weighted_score ?? 0);
  }

  private getPreferredScoreForJob(jobId: string): JobPreferenceScore | null {
    const scores = this.jobScores.filter((score) => score.job_id === jobId);
    if (scores.length === 0) {
      return null;
    }

    if (this.selectedIdentityId) {
      return scores.find((score) => score.identity_id === this.selectedIdentityId) || null;
    }

    return scores.reduce<JobPreferenceScore | null>((best, current) => {
      if (!best) {
        return current;
      }
      return (current.weighted_score || 0) > (best.weighted_score || 0) ? current : best;
    }, null);
  }

  private applyScoresToJobs(): void {
    this.jobs = this.rawJobs.map((job) => ({
      ...job,
      score: job.score ?? this.getPreferredScoreForJob(job.id),
    }));
    this.jobScores = this.jobs
      .map((job) => job.score)
      .filter((score): score is JobPreferenceScore => !!score);

    if (this.jobs.length > 0) {
      const preferredJobId =
        this.routeJobId && this.jobs.some((job) => job.id === this.routeJobId)
          ? this.routeJobId
          : this.selectedJobId;
      if (!preferredJobId || !this.jobs.some((job) => job.id === preferredJobId)) {
        this.selectedJobId = this.jobs[0].id;
      } else {
        this.selectedJobId = preferredJobId;
      }
      return;
    }

    this.selectedJobId = '';
  }

  private finishRerank(completed: number, failed: number): void {
    this.reranking = false;

    if (failed === 0) {
      this.feedbackService.showFeedback(`Re-scoring queued for ${completed} jobs.`);
      return;
    }

    this.feedbackService.showFeedback(`Re-scoring queued for ${completed} jobs, ${failed} failed.`, failed > 0);
  }

  private updateIdentityQueryParam(identityId: string): void {
    this.updateRouteQuery({ identityId: identityId || null });
  }

  private updateRouteQuery(queryParams: Record<string, string | number | null>): void {
    void this.router.navigate([], {
      relativeTo: this.route,
      queryParams,
      queryParamsHandling: 'merge',
    });
  }

  private subscribeToCrawlProgress(): void {
    this.crawlStreamSubscription?.unsubscribe();
    this.crawlStreamSubscription = this.api.subscribeToCrawlProgress().subscribe({
      next: (progress) => {
        this.crawlSnapshotsByKey.set(getCrawlSnapshotKey(progress), progress);

        if (progress.identity_id !== this.selectedIdentityId) {
          return;
        }

        if (progress.status === 'failed' || progress.status === 'rejected') {
          this.feedbackService.showFeedback(progress.message || `Crawl ${progress.status} for ${this.activeIdentityName}.`, true);
        }

        this.refreshJobsOnTerminalProgress(
          'crawl',
          progress.identity_id,
          progress.run_id,
          progress.status,
          progress.workflow_id || progress.workflow,
        );
      },
      error: () => {
        this.feedbackService.showFeedback('Lost crawl progress stream connection.', true);
      },
    });
  }

  private subscribeToScoringProgress(): void {
    this.scoringStreamSubscription?.unsubscribe();
    this.scoringStreamSubscription = this.api.subscribeToScoringProgress().subscribe({
      next: (progress) => {
        this.scoringSnapshotsByIdentity.set(progress.identity_id, progress);

        if (progress.identity_id === this.selectedIdentityId && progress.status === 'completed') {
          this.feedbackService.showFeedback(`Scoring completed for ${this.activeIdentityName}.`);
        }

        if (progress.identity_id === this.selectedIdentityId && progress.status === 'failed') {
          this.feedbackService.showFeedback(progress.message || `Scoring failed for ${this.activeIdentityName}.`, true);
        }

        this.refreshJobsOnTerminalProgress('scoring', progress.identity_id, progress.run_id, progress.status);
      },
      error: () => {
        this.feedbackService.showFeedback('Lost scoring progress stream connection.', true);
      },
    });
  }

  private setCrawlSnapshots(snapshots: CrawlProgress[]): void {
    this.crawlSnapshotsByKey.clear();
    snapshots.forEach((snapshot) => {
      this.crawlSnapshotsByKey.set(getCrawlSnapshotKey(snapshot), snapshot);
    });
  }

  private setScoringSnapshots(snapshots: ScoringProgress[]): void {
    this.scoringSnapshotsByIdentity.clear();
    snapshots.forEach((snapshot) => {
      const existing = this.scoringSnapshotsByIdentity.get(snapshot.identity_id);
      if (!existing || this.getTimestampSeconds(snapshot.updated_at) >= this.getTimestampSeconds(existing.updated_at)) {
        this.scoringSnapshotsByIdentity.set(snapshot.identity_id, snapshot);
      }
    });
  }

  private toActiveProgressSnapshot(source: ProgressSource, progress: CrawlProgress | ScoringProgress): ActiveProgressSnapshot {
    return {
      source,
      run_id: progress.run_id,
      identity_id: progress.identity_id,
      status: progress.status,
      message: progress.message,
      estimated_total: progress.estimated_total ?? 0,
      completed: progress.completed ?? 0,
      percent: progress.percent ?? 0,
    };
  }

  private getCrawlSnapshotsForIdentity(identityId: string): CrawlProgress[] {
    if (!identityId) {
      return [];
    }

    return Array.from(this.crawlSnapshotsByKey.values())
      .filter((snapshot) => snapshot.identity_id === identityId);
  }

  private getBlockingCrawlSnapshotsForIdentity(identityId: string): CrawlProgress[] {
    return this.getCrawlSnapshotsForIdentity(identityId)
      .filter((snapshot) => this.isBlockingCrawlWorkflow(snapshot.workflow_id || snapshot.workflow));
  }

  private isBlockingCrawlWorkflow(workflowId?: string | null): boolean {
    if (!workflowId || workflowId === 'queued' || workflowId === 'finalizing') {
      return true;
    }

    return workflowId.startsWith('crawler_');
  }

  private pickMostRelevantCrawl(crawls: CrawlProgress[]): CrawlProgress | null {
    if (!crawls.length) {
      return null;
    }

    const prioritized = [...crawls].sort((left, right) => {
      const leftRank = getCrawlStatusRank(left.status);
      const rightRank = getCrawlStatusRank(right.status);
      if (leftRank !== rightRank) {
        return rightRank - leftRank;
      }

      return this.getTimestampSeconds(right.updated_at) - this.getTimestampSeconds(left.updated_at);
    });

    return prioritized[0] || null;
  }

  private refreshJobsOnTerminalProgress(
    source: ProgressSource,
    identityId: string,
    runId: string,
    status: string,
    workflowId?: string,
  ): void {
    if (!identityId || !runId) {
      return;
    }

    if (identityId !== this.selectedIdentityId) {
      return;
    }

    if (status !== 'completed' && status !== 'failed' && status !== 'rejected') {
      return;
    }

    const completionKey = `${source}:${identityId}:${runId}:${status}`;
    if (this.completedProgressEvents.has(completionKey)) {
      return;
    }

    this.completedProgressEvents.add(completionKey);

    if (source === 'crawl' && workflowId === 'enrichment_retiring_jobs') {
      return;
    }

    if (source === 'scoring') {
      this.reloadScoresOnly();
    } else {
      this.loadData();
    }
  }

  private reloadScoresOnly(): void {
    this.loadData();
  }

  private getTimestampSeconds(value?: string | { seconds: number; nanos: number } | null): number {
    if (!value) {
      return 0;
    }
    if (typeof value === 'string') {
      return Math.floor(new Date(value).getTime() / 1000);
    }
    return value.seconds || 0;
  }

  private checkDisplayedJobs(): void {
    if (!this.selectedIdentityId) {
      return;
    }
    this.filteredJobs.forEach((job) => {
      if (!job.id || this.checkedJobIds.has(job.id)) {
        return;
      }
      this.checkedJobIds.add(job.id);
      this.api.checkJobDescription(job.id, this.selectedIdentityId).subscribe({ error: () => {} });
    });
  }

  private subscribeToJobUpdates(): void {
    this.jobUpdateStreamSubscription?.unsubscribe();
    this.jobUpdateStreamSubscription = this.api.subscribeToJobUpdates().subscribe({
      next: (event: JobUpdateEvent) => {
        if (event.job_id) {
          this.reloadSingleJob(event.job_id);
        }
      },
      error: () => {
        this.feedbackService.showFeedback('Lost job updates stream connection.', true);
      },
    });
  }

  private reloadSingleJob(jobId: string): void {
    this.api.getJobDescription(jobId).subscribe({
      next: (updatedJob) => {
        if (!updatedJob?.id) {
          return;
        }
        const index = this.rawJobs.findIndex((j) => j.id === jobId);
        const incomingScore = (updatedJob as ScoredJobDescription).score;
        if (index >= 0) {
          const existingScore = this.rawJobs[index].score;
          this.rawJobs[index] = { ...updatedJob, score: incomingScore ?? existingScore ?? null };
        } else {
          this.rawJobs = [...this.rawJobs, { ...updatedJob, score: incomingScore ?? null }];
        }
        this.applyScoresToJobs();
      },
      error: () => {},
    });
  }
}
