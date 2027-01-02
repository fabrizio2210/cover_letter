import { Injectable, inject } from '@angular/core';
import { HttpClient } from '@angular/common/http';
import { Observable } from 'rxjs';
import {
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  LastRunWorkflowStatsResponse,
  WorkflowCumulativeJobsResponse,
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
}
