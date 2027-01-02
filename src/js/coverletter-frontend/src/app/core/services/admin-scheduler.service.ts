import { Injectable, inject } from '@angular/core';
import { HttpClient } from '@angular/common/http';
import { Observable } from 'rxjs';
import {
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  JobDiscoverySummaryResponse,
  LastRunWorkflowStatsResponse,
  WorkflowCumulativeJobsResponse,
  WorkflowRunsResponse,
} from '../../shared/models/models';

@Injectable({ providedIn: 'root' })
export class AdminSchedulerService {
  private readonly http = inject(HttpClient);

  getStatus(): Observable<CrawlerSchedulerStatus> {
    return this.http.get<CrawlerSchedulerStatus>('/api/admin/settings/scheduler');
  }

  setEnabled(scheduledCrawlEnabled: boolean): Observable<CrawlerSchedulerStatus> {
    return this.http.put<CrawlerSchedulerStatus>('/api/admin/settings/scheduler', {
      scheduled_crawl_enabled: scheduledCrawlEnabled,
    });
  }

  getActivitySummary(): Observable<ActivitySummaryResponse> {
    return this.http.get<ActivitySummaryResponse>('/api/admin/crawls/activity-summary');
  }

  getLastRunWorkflowStats(): Observable<LastRunWorkflowStatsResponse> {
    return this.http.get<LastRunWorkflowStatsResponse>('/api/admin/crawls/last-run/workflow-stats');
  }

  getWorkflowCumulativeJobs(): Observable<WorkflowCumulativeJobsResponse> {
    return this.http.get<WorkflowCumulativeJobsResponse>('/api/admin/crawls/workflow-cumulative-jobs');
  }

  getHeuristicCareersSummary(): Observable<HeuristicCareersSummaryResponse> {
    return this.http.get<HeuristicCareersSummaryResponse>(
      '/api/admin/crawls/heuristic-careers-summary'
    );
  }

  getJobDiscoverySummary(): Observable<JobDiscoverySummaryResponse> {
    return this.http.get<JobDiscoverySummaryResponse>(
      '/api/admin/crawls/job-discovery-summary'
    );
  }

  getWorkflowRuns(workflowId?: string, limit = 20): Observable<WorkflowRunsResponse> {
    const params = new URLSearchParams();
    if (workflowId) {
      params.set('workflow_id', workflowId);
    }
    if (limit > 0) {
      params.set('limit', String(limit));
    }
    const query = params.toString();
    return this.http.get<WorkflowRunsResponse>(
      `/api/admin/crawls/workflow-runs${query ? `?${query}` : ''}`
    );
  }
}
