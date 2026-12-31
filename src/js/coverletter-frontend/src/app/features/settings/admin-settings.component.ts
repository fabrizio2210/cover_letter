import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { FeedbackService } from '../../core/services/feedback.service';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivityQueueDepth,
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  LastRunWorkflowStatsItem,
  LastRunWorkflowStatsResponse,
  Timestamp,
  WorkflowCumulativeJobsItem,
  WorkflowCumulativeJobsResponse,
} from '../../shared/models/models';
import { dashboardWorkflowOrder, getWorkflowLabel } from '../../shared/utils/workflow-utils';

@Component({
  selector: 'app-admin-settings',
  standalone: true,
  imports: [CommonModule],
  templateUrl: './admin-settings.component.html',
  styleUrls: ['./admin-settings.component.css'],
})
export class AdminSettingsComponent implements OnInit {
  private readonly schedulerService = inject(AdminSchedulerService);
  private readonly feedbackService = inject(FeedbackService);

  status: CrawlerSchedulerStatus | null = null;
  loading = true;
  loadFailed = false;
  saving = false;

  activitySummary: ActivitySummaryResponse | null = null;
  activitySummaryLoading = false;
  activitySummaryError = false;

  workflowCumulativeJobs: WorkflowCumulativeJobsResponse = { workflows: [] };
  loadingWorkflowCumulativeJobs = false;
  workflowCumulativeJobsError = false;

  lastRunWorkflowStats: LastRunWorkflowStatsResponse = {
    completed_at: null,
    workflows: [],
  };
  loadingWorkflowStats = false;
  lastRunWorkflowStatsError = false;

  ngOnInit(): void {
    this.loadStatus();
    this.loadTelemetry();
  }

  refresh(): void {
    this.loadStatus();
    this.loadTelemetry();
  }

  loadStatus(): void {
    this.loading = true;
    this.loadFailed = false;
    this.schedulerService.getStatus().subscribe({
      next: (status) => {
        this.status = status;
        this.loading = false;
      },
      error: () => {
        this.loadFailed = true;
        this.loading = false;
      },
    });
  }

  loadTelemetry(): void {
    this.loadActivitySummary();
    this.loadWorkflowCumulativeJobs();
    this.loadLastRunWorkflowStats();
  }

  private loadActivitySummary(): void {
    this.activitySummaryLoading = true;
    this.activitySummaryError = false;
    const request = this.schedulerService.getActivitySummary?.();
    if (!request) {
      this.activitySummary = null;
      this.activitySummaryLoading = false;
      this.activitySummaryError = true;
      return;
    }
    request.subscribe({
      next: (summary) => {
        this.activitySummary = summary;
        this.activitySummaryLoading = false;
      },
      error: () => {
        this.activitySummary = null;
        this.activitySummaryLoading = false;
        this.activitySummaryError = true;
      },
    });
  }

  private loadWorkflowCumulativeJobs(): void {
    this.loadingWorkflowCumulativeJobs = true;
    this.workflowCumulativeJobsError = false;
    const request = this.schedulerService.getWorkflowCumulativeJobs?.();
    if (!request) {
      this.workflowCumulativeJobs = { workflows: [] };
      this.loadingWorkflowCumulativeJobs = false;
      this.workflowCumulativeJobsError = true;
      return;
    }
    request.subscribe({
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
    const request = this.schedulerService.getLastRunWorkflowStats?.();
    if (!request) {
      this.lastRunWorkflowStats = { completed_at: null, workflows: [] };
      this.loadingWorkflowStats = false;
      this.lastRunWorkflowStatsError = true;
      return;
    }
    request.subscribe({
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

  toggleEnabled(enabled: boolean): void {
    if (this.saving) {
      return;
    }
    this.saving = true;
    this.schedulerService.setEnabled(enabled).subscribe({
      next: (status) => {
        this.status = status;
        this.saving = false;
        this.feedbackService.showFeedback(
          status.scheduled_crawl_enabled ? 'Scheduled crawling enabled.' : 'Scheduled crawling disabled.'
        );
      },
      error: (err: HttpErrorResponse) => {
        this.saving = false;
        const message = err?.error?.error || 'Failed to update scheduler settings.';
        this.feedbackService.showFeedback(message, true);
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
