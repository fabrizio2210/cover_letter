/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of, throwError } from 'rxjs';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  LastRunWorkflowStatsResponse,
  WorkflowCumulativeJobsResponse,
} from '../../shared/models/models';
import { AdminDashboardComponent } from './admin-dashboard.component';

describe('AdminDashboardComponent', () => {
  let fixture: ComponentFixture<AdminDashboardComponent>;
  let component: AdminDashboardComponent;
  let schedulerService: jasmine.SpyObj<AdminSchedulerService>;

  const emptyQueueDepth = {
    crawler_trigger: 0,
    crawler_ycombinator: 0,
    crawler_hackernews: 0,
    crawler_ats_job_extraction: 0,
    crawler_levelsfyi: 0,
    crawler_4dayweek: 0,
    crawler_enrichment_ats: 0,
    job_scoring: 0,
  };

  const activity: ActivitySummaryResponse = {
    identity_id: '',
    active_workflows: [],
    global_queue_depth: emptyQueueDepth,
  };
  const cumulative: WorkflowCumulativeJobsResponse = {
    workflows: [
      { workflow_id: 'crawler_ycombinator', discovered_jobs_cumulative: 12 },
      { workflow_id: 'crawler_ats_job_extraction', discovered_jobs_cumulative: 22 },
    ],
  };
  const lastRun: LastRunWorkflowStatsResponse = {
    completed_at: { seconds: 100, nanos: 0 },
    workflows: [
      { workflow_id: 'crawler_ycombinator', discovered_jobs: 0, discovered_companies: 3 },
      { workflow_id: 'crawler_ats_job_extraction', discovered_jobs: 8, discovered_companies: 0 },
    ],
  };
  const status: CrawlerSchedulerStatus = {
    scheduled_crawl_enabled: true,
    env_enabled: true,
    effective_enabled: true,
    env_override_active: false,
    scheduler_online: true,
    cron: '0 */6 * * *',
    running: false,
    heartbeat_at: { seconds: 100, nanos: 0 },
    next_tick_at: null,
    last_tick_at: null,
    last_tick_summary: null,
    queued_triggers: 2,
    active_runs: 1,
    updated_at: null,
  };
  const heuristic: HeuristicCareersSummaryResponse = {
    tracked_companies: 293,
    vendor_hinted_companies: 43,
    outcomes: {
      ats_found: 5,
      non_ats_careers_found: 95,
      js_shell: 11,
      not_found: 182,
      terminal_failure: 7,
    },
    top_missing_vendors: [
      { vendor: 'bamboohr', count: 16, non_ats: 14, other: 2 },
      { vendor: 'jazzhr', count: 4, non_ats: 3, other: 1 },
    ],
    supported_ats: [
      { vendor: 'ashby', count: 2 },
      { vendor: 'lever', count: 2 },
    ],
  };

  beforeEach(() => {
    schedulerService = jasmine.createSpyObj('AdminSchedulerService', [
      'getStatus',
      'getActivitySummary',
      'getWorkflowCumulativeJobs',
      'getLastRunWorkflowStats',
      'getHeuristicCareersSummary',
    ]);
    schedulerService.getStatus.and.returnValue(of(status));
    schedulerService.getActivitySummary.and.returnValue(of(activity));
    schedulerService.getWorkflowCumulativeJobs.and.returnValue(of(cumulative));
    schedulerService.getLastRunWorkflowStats.and.returnValue(of(lastRun));
    schedulerService.getHeuristicCareersSummary.and.returnValue(of(heuristic));

    TestBed.configureTestingModule({
      imports: [AdminDashboardComponent],
      providers: [provideRouter([]), { provide: AdminSchedulerService, useValue: schedulerService }],
    });
    fixture = TestBed.createComponent(AdminDashboardComponent);
    component = fixture.componentInstance;
  });

  it('renders heuristic discovery stats and top missing vendors', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Heuristic Careers Discovery');
    expect(text).toContain('Tracked companies');
    expect(text).toContain('293');
    expect(text).toContain('Top missing vendors');
    expect(text).toContain('bamboohr');
    expect(text).toContain('16 total');
    expect(text).toContain('Supported ATS found by heuristic');
  });

  it('renders scheduler, queues, cumulative and last-run telemetry', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(schedulerService.getActivitySummary).toHaveBeenCalled();
    expect(schedulerService.getWorkflowCumulativeJobs).toHaveBeenCalled();
    expect(schedulerService.getLastRunWorkflowStats).toHaveBeenCalled();
    expect(text).toContain('Crawler Telemetry & Queues');
    expect(text).toContain('No pending work');
    expect(text).toContain('Cumulative Discoveries by Workflow');
    expect(text).toContain('Last Completed Run per Workflow');
    expect(text).toContain('22');
    expect(text).toContain('8');
  });

  it('keeps other sections visible when heuristic stats fail', () => {
    schedulerService.getHeuristicCareersSummary.and.returnValue(throwError(() => new Error('mongo down')));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain("We couldn't load heuristic careers statistics.");
    expect(text).toContain('Crawler Scheduler');
    expect(text).toContain('No pending work');
  });

  it('shows an empty vendor state and empty last-run state', () => {
    schedulerService.getHeuristicCareersSummary.and.returnValue(of({
      ...heuristic,
      top_missing_vendors: [],
      supported_ats: [],
    }));
    schedulerService.getLastRunWorkflowStats.and.returnValue(of({ completed_at: null, workflows: [] }));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('No missing vendor hints recorded yet.');
    expect(text).toContain('No supported ATS boards found yet.');
    expect(text).toContain('No completed crawl run is available yet.');
  });
});
