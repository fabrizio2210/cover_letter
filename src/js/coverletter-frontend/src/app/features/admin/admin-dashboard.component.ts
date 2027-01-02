import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivityQueueDepth,
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  LastRunWorkflowStatsItem,
  LastRunWorkflowStatsResponse,
  Timestamp,
  WorkflowCumulativeJobsItem,
  WorkflowCumulativeJobsResponse,
} from '../../shared/models/models';
import { dashboardWorkflowOrder, getWorkflowLabel } from '../../shared/utils/workflow-utils';
import { AdminNavComponent } from './admin-nav.component';

@Component({
  selector: 'app-admin-dashboard',
  standalone: true,
  imports: [CommonModule, AdminNavComponent],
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

  heuristicSummary: HeuristicCareersSummaryResponse | null = null;
  heuristicSummaryLoading = true;
  heuristicSummaryError = false;

  ngOnInit(): void {
    this.refresh();
  }

  refresh(): void {
    this.loadStatus();
    this.loadTelemetry();
    this.loadHeuristicSummary();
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

  formatTimestamp(value: Timestamp | null | undefined): string {
    if (!value) {
      return '—';
    }
    const date = new Date((value.seconds || 0) * 1000 + Math.floor((value.nanos || 0) / 1_000_000));
    return Number.isNaN(date.getTime()) ? '—' : date.toISOString().replace('.000Z', 'Z');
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

  getCumulativeCounterLabel(workflowId: WorkflowCumulativeJobsItem['workflow_id']): string {
    return workflowId === 'crawler_ycombinator' ? 'Discovered companies' : 'Discovered jobs';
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
      queueDepth.job_scoring === 0;
  }
}
