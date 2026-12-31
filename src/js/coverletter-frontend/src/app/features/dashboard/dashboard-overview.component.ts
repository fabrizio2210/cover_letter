import { Component, OnDestroy, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { Router } from '@angular/router';
import { Subscription } from 'rxjs';
import { ApiService } from '../../core/services/api.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import {
  CrawlProgress,
  Identity,
  JobAlert,
  ScoredJobDescription,
  ScoringProgress,
  Timestamp,
} from '../../shared/models/models';
import { getCrawlSnapshotKey, getCrawlStatusRank } from '../../shared/utils/workflow-utils';

@Component({
  selector: 'app-dashboard-overview',
  standalone: true,
  imports: [CommonModule],
  templateUrl: './dashboard-overview.component.html',
  styleUrls: ['./dashboard-overview.component.css']
})
export class DashboardOverviewComponent implements OnInit, OnDestroy {
  private apiService = inject(ApiService);
  private jobAlertsService = inject(JobAlertsService);
  private router = inject(Router);

  // Summary metrics
  identities: Identity[] = [];
  totalJobsScrapedCount = 0;
  topAiScoredCount = 0;
  savedAlerts: JobAlert[] = [];

  // Top matches feed
  topScoredJobs: ScoredJobDescription[] = [];
  loadingJobs = false;
  loadingStats = false;
  loadingIdentities = false;
  loadingAlerts = false;

  // Search status state
  activeCrawl: CrawlProgress | null = null;
  lastCompletedAt: string | Timestamp | null = null;
  checklistDismissed = false;

  private crawlSnapshotsByKey = new Map<string, CrawlProgress>();
  private scoringSnapshotsByIdentity = new Map<string, ScoringProgress>();
  private crawlStreamSubscription?: Subscription;
  private scoringStreamSubscription?: Subscription;

  private identitiesLoaded = false;
  private statsLoaded = false;
  private alertsLoaded = false;
  private crawlSnapshotsLoaded = false;

  ngOnInit(): void {
    this.checklistDismissed = this.readChecklistDismissed();
    this.loadIdentities();
    this.loadStats();
    this.loadTopScoredJobs();
    this.loadSavedAlerts();
    this.loadActiveSnapshots();
    this.subscribeToProgress();
  }

  ngOnDestroy(): void {
    this.crawlStreamSubscription?.unsubscribe();
    this.scoringStreamSubscription?.unsubscribe();
  }

  get hasActiveCrawl(): boolean {
    if (this.activeCrawl?.status === 'queued' || this.activeCrawl?.status === 'running') {
      return true;
    }
    return Array.from(this.crawlSnapshotsByKey.values()).some(
      (crawl) => crawl.status === 'queued' || crawl.status === 'running',
    );
  }

  get hasActiveScoring(): boolean {
    return Array.from(this.scoringSnapshotsByIdentity.values()).some(
      (scoring) => scoring.status === 'running',
    );
  }

  get hasActiveSearch(): boolean {
    return this.hasActiveCrawl || this.hasActiveScoring;
  }

  get activeProfileName(): string {
    const activeIdentityId = this.getActiveIdentityId();
    if (activeIdentityId) {
      const identity = this.identities.find((candidate) => candidate.id === activeIdentityId);
      if (identity) {
        return identity.name || identity.identity;
      }
    }
    return 'your Job Profile';
  }

  get preferredProfileId(): string {
    const activeIdentityId = this.getActiveIdentityId();
    if (activeIdentityId && this.identities.some((identity) => identity.id === activeIdentityId)) {
      return activeIdentityId;
    }
    return this.identities[0]?.id || '';
  }

  get lastRunCompletedLabel(): string {
    if (!this.lastCompletedAt) {
      return '';
    }
    if (typeof this.lastCompletedAt === 'string') {
      const parsed = new Date(this.lastCompletedAt);
      return Number.isNaN(parsed.getTime()) ? '' : parsed.toLocaleString();
    }
    const timestamp = this.lastCompletedAt;
    const parsed = new Date((timestamp.seconds || 0) * 1000 + Math.floor((timestamp.nanos || 0) / 1_000_000));
    return Number.isNaN(parsed.getTime()) ? '' : parsed.toLocaleString();
  }

  get searchStatusLine(): string {
    if (this.hasActiveSearch) {
      return `Finding and scoring jobs for ${this.activeProfileName}…`;
    }
    if (this.lastRunCompletedLabel) {
      return `Ready — last search completed ${this.lastRunCompletedLabel}`;
    }
    return 'Ready — no searches yet';
  }

  get hasProfileStepComplete(): boolean {
    return this.identities.some(
      (identity) => (identity.roles || []).map((role) => role.trim()).filter(Boolean).length > 0,
    );
  }

  get hasSearchStepComplete(): boolean {
    return this.hasActiveCrawl || this.totalJobsScrapedCount > 0;
  }

  get hasAlertStepComplete(): boolean {
    return this.savedAlerts.length > 0;
  }

  get showGettingStarted(): boolean {
    if (this.checklistDismissed || !this.checklistStateLoaded) {
      return false;
    }
    return !(this.hasProfileStepComplete && this.hasSearchStepComplete);
  }

  private get checklistStateLoaded(): boolean {
    return (
      this.identitiesLoaded &&
      this.statsLoaded &&
      this.alertsLoaded &&
      this.crawlSnapshotsLoaded
    );
  }

  dismissChecklist(): void {
    this.checklistDismissed = true;
    try {
      localStorage.setItem(this.checklistDismissedStorageKey(), 'true');
    } catch {
      // Ignore storage errors and keep in-memory dismissal.
    }
  }

  private checklistDismissedStorageKey(): string {
    return `onboarding.checklistDismissed:${this.userScope()}`;
  }

  private userScope(): string {
    try {
      const token = localStorage.getItem('token');
      const payloadPart = token?.split('.')[1];
      if (!payloadPart) {
        return 'default';
      }
      const base64 = payloadPart.replace(/-/g, '+').replace(/_/g, '/');
      const padded = base64.padEnd(base64.length + (4 - (base64.length % 4)) % 4, '=');
      const payload = JSON.parse(atob(padded)) as { sub?: unknown };
      return typeof payload.sub === 'string' && payload.sub.trim() ? payload.sub.trim() : 'default';
    } catch {
      return 'default';
    }
  }

  private readChecklistDismissed(): boolean {
    try {
      return localStorage.getItem(this.checklistDismissedStorageKey()) === 'true';
    } catch {
      return false;
    }
  }

  getCompanyInitials(company: string): string {
    return company
      .split(' ')
      .map(word => word[0])
      .join('')
      .toUpperCase()
      .slice(0, 2);
  }

  getJobTags(job: ScoredJobDescription): string[] {
    const tags: string[] = [];

    if (job.platform) {
      tags.push(job.platform);
    }

    if (job.location) {
      tags.push(job.location);
    }

    if (job.score?.scoring_status) {
      tags.push(job.score.scoring_status);
    }

    return tags.slice(0, 3);
  }

  formatMatchScore(job: ScoredJobDescription): string {
    const score = job.score;
    if (!score || score.weighted_score_available === false) {
      return 'N/A';
    }
    if (typeof score.weighted_score !== 'number' || Number.isNaN(score.weighted_score)) {
      return 'N/A';
    }
    return score.weighted_score.toFixed(1);
  }

  openTopMatch(job: ScoredJobDescription): void {
    const queryParams: Record<string, string> = { jobId: job.id };
    const identityId = job.score?.identity_id || this.preferredProfileId;
    if (identityId) {
      queryParams['identityId'] = identityId;
    }
    void this.router.navigate(['/dashboard/job-discovery'], { queryParams });
  }

  navigateTo(path: string, event?: Event, queryParams?: Record<string, string>): void {
    event?.preventDefault();
    if (queryParams) {
      void this.router.navigate([path], { queryParams });
      return;
    }
    void this.router.navigate([path]);
  }

  get findJobsHref(): string {
    return this.preferredProfileId
      ? `/dashboard/job-discovery?identityId=${encodeURIComponent(this.preferredProfileId)}`
      : '/dashboard/job-discovery';
  }

  private loadIdentities(): void {
    this.loadingIdentities = true;
    const request = this.apiService.getIdentities?.();
    if (!request) {
      this.identities = [];
      this.loadingIdentities = false;
      this.identitiesLoaded = true;
      return;
    }
    request.subscribe({
      next: (identities) => {
        this.identities = identities || [];
        this.loadingIdentities = false;
        this.identitiesLoaded = true;
      },
      error: () => {
        this.identities = [];
        this.loadingIdentities = false;
        this.identitiesLoaded = true;
      },
    });
  }

  private loadSavedAlerts(): void {
    this.loadingAlerts = true;
    const request = this.jobAlertsService.listAlerts?.();
    if (!request) {
      this.savedAlerts = [];
      this.loadingAlerts = false;
      this.alertsLoaded = true;
      return;
    }
    request.subscribe({
      next: (alerts) => {
        this.savedAlerts = alerts || [];
        this.loadingAlerts = false;
        this.alertsLoaded = true;
      },
      error: () => {
        this.savedAlerts = [];
        this.loadingAlerts = false;
        this.alertsLoaded = true;
      },
    });
  }

  private async loadStats(): Promise<void> {
    this.loadingStats = true;
    try {
      const totalRequest = typeof this.apiService.getTotalJobsScrapedCount === 'function'
        ? this.apiService.getTotalJobsScrapedCount()
        : Promise.resolve(0);
      const topRequest = typeof this.apiService.getTopScoredJobsCount === 'function'
        ? this.apiService.getTopScoredJobsCount()
        : Promise.resolve(0);
      const [total, topScored] = await Promise.all([totalRequest, topRequest]);

      this.totalJobsScrapedCount = total;
      this.topAiScoredCount = topScored;
    } catch (error) {
      console.error('Error loading stats:', error);
      // Silently fail - stats will show 0
    } finally {
      this.loadingStats = false;
      this.statsLoaded = true;
    }
  }

  private async loadTopScoredJobs(): Promise<void> {
    this.loadingJobs = true;
    try {
      const request = typeof this.apiService.getTopScoredJobs === 'function'
        ? this.apiService.getTopScoredJobs()
        : Promise.resolve([]);
      this.topScoredJobs = await request;
    } catch (error) {
      console.error('Error loading jobs:', error);
    } finally {
      this.loadingJobs = false;
    }
  }

  private loadActiveSnapshots(): void {
    const crawlRequest = this.apiService.getActiveCrawls?.();
    if (crawlRequest) {
      crawlRequest.subscribe({
        next: (crawls) => {
          this.setCrawlSnapshots(crawls || []);
          this.crawlSnapshotsLoaded = true;
        },
        error: () => {
          this.setCrawlSnapshots([]);
          this.crawlSnapshotsLoaded = true;
        },
      });
    } else {
      this.crawlSnapshotsLoaded = true;
    }

    const scoringRequest = this.apiService.getActiveScoring?.();
    if (scoringRequest) {
      scoringRequest.subscribe({
        next: (scoring) => this.setScoringSnapshots(scoring || []),
        error: () => this.setScoringSnapshots([]),
      });
    }
  }

  private subscribeToProgress(): void {
    const crawlStream = this.apiService.subscribeToCrawlProgress?.();
    if (crawlStream) {
      this.crawlStreamSubscription = crawlStream.subscribe({
        next: (progress) => {
          this.crawlSnapshotsByKey.set(getCrawlSnapshotKey(progress), progress);
          this.recomputeActiveState();
          if (progress.status === 'completed' || progress.status === 'failed' || progress.status === 'rejected') {
            void this.loadStats();
            void this.loadTopScoredJobs();
          }
        },
        error: () => {
          // Job Discovery surfaces stream connection errors more directly.
        },
      });
    }

    const scoringStream = this.apiService.subscribeToScoringProgress?.();
    if (scoringStream) {
      this.scoringStreamSubscription = scoringStream.subscribe({
        next: (progress) => {
          this.scoringSnapshotsByIdentity.set(progress.identity_id, progress);
          if (progress.status === 'completed') {
            void this.loadStats();
            void this.loadTopScoredJobs();
          }
        },
        error: () => {
          // Job Discovery surfaces stream connection errors more directly.
        },
      });
    }
  }

  private setCrawlSnapshots(crawls: CrawlProgress[]): void {
    this.crawlSnapshotsByKey.clear();
    crawls.forEach((crawl) => {
      this.crawlSnapshotsByKey.set(getCrawlSnapshotKey(crawl), crawl);
    });
    this.recomputeActiveState();
  }

  private setScoringSnapshots(snapshots: ScoringProgress[]): void {
    this.scoringSnapshotsByIdentity.clear();
    snapshots.forEach((snapshot) => {
      this.scoringSnapshotsByIdentity.set(snapshot.identity_id, snapshot);
    });
  }

  private recomputeActiveState(): void {
    const crawls = Array.from(this.crawlSnapshotsByKey.values());
    const activeCrawls = crawls
      .filter((crawl) => crawl.status === 'queued' || crawl.status === 'running')
      .sort((left, right) => {
        const rankDiff = getCrawlStatusRank(right.status) - getCrawlStatusRank(left.status);
        if (rankDiff !== 0) {
          return rankDiff;
        }
        return this.getTimestampSeconds(right.updated_at) - this.getTimestampSeconds(left.updated_at);
      });
    this.activeCrawl = activeCrawls[0] || null;

    const terminalSnapshots = crawls.filter(
      (crawl) => crawl.status === 'completed' || crawl.status === 'failed' || crawl.status === 'rejected',
    );
    let latestTimestamp: string | Timestamp | null = null;
    let latestSeconds = -1;
    terminalSnapshots.forEach((crawl) => {
      const value = crawl.finished_at || crawl.updated_at || null;
      const seconds = this.getTimestampSeconds(value);
      if (value && seconds >= latestSeconds) {
        latestTimestamp = value;
        latestSeconds = seconds;
      }
    });
    this.lastCompletedAt = latestTimestamp;
  }

  private getActiveIdentityId(): string {
    if (this.activeCrawl?.identity_id) {
      return this.activeCrawl.identity_id;
    }
    const runningScoring = Array.from(this.scoringSnapshotsByIdentity.values())
      .find((snapshot) => snapshot.status === 'running');
    return runningScoring?.identity_id || '';
  }

  private getTimestampSeconds(value?: string | Timestamp | null): number {
    if (!value) {
      return 0;
    }
    if (typeof value === 'string') {
      const time = new Date(value).getTime();
      return Number.isNaN(time) ? 0 : Math.floor(time / 1000);
    }
    return value.seconds || 0;
  }
}
