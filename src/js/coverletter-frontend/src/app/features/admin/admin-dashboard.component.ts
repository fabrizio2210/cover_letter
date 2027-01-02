import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivityQueueDepth,
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  JobDiscoverySummaryResponse,
  LastRunWorkflowStatsItem,
  LastRunWorkflowStatsResponse,
  Timestamp,
  WorkflowCumulativeJobsItem,
  WorkflowCumulativeJobsResponse,
  WorkflowRunsResponse,
} from '../../shared/models/models';
import { dashboardWorkflowOrder, getWorkflowLabel } from '../../shared/utils/workflow-utils';
import { MetricInfoComponent } from '../../shared/components/metric-info.component';
import { AdminNavComponent } from './admin-nav.component';

@Component({
  selector: 'app-admin-dashboard',
  standalone: true,
  imports: [CommonModule, AdminNavComponent, MetricInfoComponent],
  templateUrl: './admin-dashboard.component.html',
  styleUrls: ['../settings/admin-settings.component.css', './admin-dashboard.component.css'],
})
export class AdminDashboardComponent implements OnInit {
  private readonly schedulerService = inject(AdminSchedulerService);

  status: CrawlerSchedulerStatus | null = null;
  loadingStatus = true;
  statusError = false;

  activitySummary: ActivitySummaryResponse | null = null;
  activitySummaryLoading = true;
  activitySummaryError = false;

  workflowCumulativeJobs: WorkflowCumulativeJobsResponse = { workflows: [] };
  loadingWorkflowCumulativeJobs = true;
  workflowCumulativeJobsError = false;

  lastRunWorkflowStats: LastRunWorkflowStatsResponse = { completed_at: null, workflows: [] };
  loadingWorkflowStats = true;
  lastRunWorkflowStatsError = false;

  workflowRuns: WorkflowRunsResponse = { runs: [] };
  loadingWorkflowRuns = true;
  workflowRunsError = false;

  heuristicSummary: HeuristicCareersSummaryResponse | null = null;
  heuristicSummaryLoading = true;
  heuristicSummaryError = false;

  jobDiscoverySummary: JobDiscoverySummaryResponse | null = null;
  jobDiscoverySummaryLoading = true;
  jobDiscoverySummaryError = false;

  ngOnInit(): void {
    this.refresh();
  }

  refresh(): void {
    this.loadStatus();
    this.loadTelemetry();
    this.loadHeuristicSummary();
    this.loadJobDiscoverySummary();
  }

  loadStatus(): void {
    this.loadingStatus = true;
    this.statusError = false;
    this.schedulerService.getStatus().subscribe({
      next: (status) => {
        this.status = status;
        this.loadingStatus = false;
      },
      error: () => {
        this.status = null;
        this.statusError = true;
        this.loadingStatus = false;
      },
    });
  }

  loadTelemetry(): void {
    this.loadActivitySummary();
    this.loadWorkflowCumulativeJobs();
    this.loadLastRunWorkflowStats();
    this.loadWorkflowRuns();
  }

  loadHeuristicSummary(): void {
    this.heuristicSummaryLoading = true;
    this.heuristicSummaryError = false;
    this.schedulerService.getHeuristicCareersSummary().subscribe({
      next: (summary) => {
        this.heuristicSummary = summary;
        this.heuristicSummaryLoading = false;
      },
      error: () => {
        this.heuristicSummary = null;
        this.heuristicSummaryError = true;
        this.heuristicSummaryLoading = false;
      },
    });
  }

  loadJobDiscoverySummary(): void {
    this.jobDiscoverySummaryLoading = true;
    this.jobDiscoverySummaryError = false;
    this.schedulerService.getJobDiscoverySummary().subscribe({
      next: (summary) => {
        this.jobDiscoverySummary = summary;
        this.jobDiscoverySummaryLoading = false;
      },
      error: () => {
        this.jobDiscoverySummary = null;
        this.jobDiscoverySummaryError = true;
        this.jobDiscoverySummaryLoading = false;
      },
    });
  }

  private loadActivitySummary(): void {
    this.activitySummaryLoading = true;
    this.activitySummaryError = false;
    this.schedulerService.getActivitySummary().subscribe({
      next: (summary) => {
        this.activitySummary = summary;
        this.activitySummaryLoading = false;
      },
      error: () => {
        this.activitySummary = null;
        this.activitySummaryError = true;
        this.activitySummaryLoading = false;
      },
    });
  }

  private loadWorkflowCumulativeJobs(): void {
    this.loadingWorkflowCumulativeJobs = true;
    this.workflowCumulativeJobsError = false;
    this.schedulerService.getWorkflowCumulativeJobs().subscribe({
      next: (response) => {
        this.workflowCumulativeJobs = response || { workflows: [] };
        this.loadingWorkflowCumulativeJobs = false;
      },
      error: () => {
        this.workflowCumulativeJobs = { workflows: [] };
        this.loadingWorkflowCumulativeJobs = false;
        this.workflowCumulativeJobsError = true;
      },
    });
  }

  private loadLastRunWorkflowStats(): void {
    this.loadingWorkflowStats = true;
    this.lastRunWorkflowStatsError = false;
    this.schedulerService.getLastRunWorkflowStats().subscribe({
      next: (response) => {
        this.lastRunWorkflowStats = response || { completed_at: null, workflows: [] };
        this.loadingWorkflowStats = false;
      },
      error: () => {
        this.lastRunWorkflowStats = { completed_at: null, workflows: [] };
        this.loadingWorkflowStats = false;
        this.lastRunWorkflowStatsError = true;
      },
    });
  }

  loadWorkflowRuns(): void {
    this.loadingWorkflowRuns = true;
    this.workflowRunsError = false;
    this.schedulerService.getWorkflowRuns(undefined, 20).subscribe({
      next: (response) => {
        this.workflowRuns = response || { runs: [] };
        this.loadingWorkflowRuns = false;
      },
      error: () => {
        this.workflowRuns = { runs: [] };
        this.loadingWorkflowRuns = false;
        this.workflowRunsError = true;
      },
    });
  }

  statusLabel(): string {
    if (!this.status) {
      return '';
    }
    if (!this.status.scheduler_online) {
      return 'Scheduler offline';
    }
    if (this.status.env_override_active) {
      return 'Overridden by environment';
    }
    return this.status.effective_enabled ? 'Enabled' : 'Disabled';
  }

  statusClass(): string {
    if (!this.status || !this.status.scheduler_online) {
      return 'offline';
    }
    if (this.status.env_override_active) {
      return 'overridden';
    }
    return this.status.effective_enabled ? 'enabled' : 'disabled';
  }

  formatTimestamp(value: Timestamp | string | null | undefined): string {
    if (!value) {
      return '—';
    }
    const date = typeof value === 'string'
      ? new Date(value)
      : new Date((value.seconds || 0) * 1000 + Math.floor((value.nanos || 0) / 1_000_000));
    return Number.isNaN(date.getTime()) ? '—' : date.toISOString().replace('.000Z', 'Z');
  }

  formatDuration(durationMs: number | undefined): string {
    if (!durationMs || durationMs <= 0) {
      return '—';
    }
    if (durationMs < 1000) {
      return `${durationMs} ms`;
    }
    const totalSeconds = durationMs / 1000;
    if (totalSeconds < 60) {
      return `${totalSeconds.toFixed(1)} s`;
    }
    const minutes = Math.floor(totalSeconds / 60);
    const seconds = Math.round(totalSeconds % 60);
    return `${minutes}m ${seconds}s`;
  }

  get workflowStatsRows(): LastRunWorkflowStatsItem[] {
    const rowsById = new Map(
      this.lastRunWorkflowStats.workflows.map((workflow) => [workflow.workflow_id, workflow])
    );
    return dashboardWorkflowOrder
      .map((workflowId) => rowsById.get(workflowId))
      .filter((workflow): workflow is LastRunWorkflowStatsItem => !!workflow);
  }

  get hasWorkflowStats(): boolean {
    return this.workflowStatsRows.length > 0;
  }

  get workflowCumulativeJobsRows(): WorkflowCumulativeJobsItem[] {
    const rowsById = new Map(
      this.workflowCumulativeJobs.workflows.map((workflow) => [workflow.workflow_id, workflow])
    );
    return dashboardWorkflowOrder.map((workflowId) => {
      const row = rowsById.get(workflowId);
      return row || { workflow_id: workflowId, discovered_jobs_cumulative: 0 };
    });
  }

  get lastRunCompletedAtLabel(): string {
    const timestamp = this.lastRunWorkflowStats.completed_at;
    if (!timestamp) {
      return '';
    }
    const completedAt = typeof timestamp === 'string'
      ? new Date(timestamp)
      : new Date((timestamp.seconds || 0) * 1000 + Math.floor((timestamp.nanos || 0) / 1_000_000));
    return Number.isNaN(completedAt.getTime()) ? '' : completedAt.toLocaleString();
  }

  get topVendorMax(): number {
    const vendors = this.heuristicSummary?.top_missing_vendors || [];
    return vendors.reduce((max, vendor) => Math.max(max, vendor.count), 0) || 1;
  }

  vendorShare(count: number): number {
    return Math.max(4, Math.round((count / this.topVendorMax) * 100));
  }

  getWorkflowLabel(workflowId: string): string {
    return getWorkflowLabel(workflowId);
  }

  get jobDiscoveryGeneratedAtLabel(): string {
    if (!this.jobDiscoverySummary?.generated_at) {
      return '';
    }
    const date = new Date(this.jobDiscoverySummary.generated_at);
    return Number.isNaN(date.getTime()) ? '' : date.toLocaleString();
  }

  get atsCompaniesWithOpenJobsRate(): number {
    const funnel = this.jobDiscoverySummary?.funnel;
    if (!funnel || funnel.ats_resolved_companies <= 0) {
      return 0;
    }
    return Math.round((funnel.ats_companies_with_open_jobs / funnel.ats_resolved_companies) * 100);
  }

  getCumulativeCounterLabel(workflowId: WorkflowCumulativeJobsItem['workflow_id']): string {
    return this.isCompanyDiscoveryWorkflow(workflowId) ? 'Discovered companies' : 'Discovered jobs';
  }

  getCumulativeInserted(item: WorkflowCumulativeJobsItem): number {
    return this.isCompanyDiscoveryWorkflow(item.workflow_id)
      ? (item.inserted_companies_cumulative ?? 0)
      : (item.inserted_jobs_cumulative ?? 0);
  }

  getCumulativeUpdated(item: WorkflowCumulativeJobsItem): number {
    return this.isCompanyDiscoveryWorkflow(item.workflow_id)
      ? (item.updated_companies_cumulative ?? 0)
      : (item.updated_jobs_cumulative ?? 0);
  }

  hasCumulativeBreakdown(item: WorkflowCumulativeJobsItem): boolean {
    return this.getCumulativeInserted(item) + this.getCumulativeUpdated(item) > 0;
  }

  private isCompanyDiscoveryWorkflow(workflowId: string): boolean {
    return workflowId === 'crawler_ycombinator' || workflowId === 'crawler_hackernews';
  }

  isQueueEmpty(queueDepth: ActivityQueueDepth | null | undefined): boolean {
    if (!queueDepth) {
      return true;
    }
    return queueDepth.crawler_trigger === 0 &&
      queueDepth.crawler_ycombinator === 0 &&
      queueDepth.crawler_hackernews === 0 &&
      queueDepth.crawler_ats_job_extraction === 0 &&
      queueDepth.crawler_levelsfyi === 0 &&
      queueDepth.crawler_4dayweek === 0 &&
      queueDepth.crawler_enrichment_ats === 0 &&
      queueDepth.enrichment_heuristic_careers === 0 &&
      queueDepth.enrichment_retiring_jobs === 0 &&
      queueDepth.job_scoring === 0;
  }
}
