/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of, throwError } from 'rxjs';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  HeuristicCareersSummaryResponse,
  JobDiscoverySummaryResponse,
  LastRunWorkflowStatsResponse,
  WorkflowCumulativeJobsResponse,
  WorkflowRunsResponse,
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
    enrichment_heuristic_careers: 0,
    enrichment_retiring_jobs: 0,
    job_scoring: 0,
  };

  const activity: ActivitySummaryResponse = {
    identity_id: '',
    active_workflows: [],
    global_queue_depth: emptyQueueDepth,
  };
  const cumulative: WorkflowCumulativeJobsResponse = {
    workflows: [
      {
        workflow_id: 'crawler_ycombinator',
        discovered_jobs_cumulative: 12,
        inserted_companies_cumulative: 3,
        updated_companies_cumulative: 9,
      },
      {
        workflow_id: 'crawler_ats_job_extraction',
        discovered_jobs_cumulative: 22,
        inserted_jobs_cumulative: 10,
        updated_jobs_cumulative: 12,
      },
    ],
  };
  const lastRun: LastRunWorkflowStatsResponse = {
    completed_at: { seconds: 100, nanos: 0 },
    workflows: [
      {
        workflow_id: 'crawler_ycombinator',
        discovered_jobs: 0,
        discovered_companies: 3,
        inserted_companies: 1,
        updated_companies: 2,
        completed_at: { seconds: 100, nanos: 0 },
        duration_ms: 1200,
        run_id: 'run-yc',
        status: 'completed',
      },
      {
        workflow_id: 'crawler_ats_job_extraction',
        discovered_jobs: 8,
        discovered_companies: 0,
        inserted_jobs: 5,
        updated_jobs: 3,
        completed_at: { seconds: 100, nanos: 0 },
        duration_ms: 2500,
        run_id: 'run-ats',
        status: 'completed',
      },
    ],
  };
  const workflowRuns: WorkflowRunsResponse = {
    runs: [
      {
        workflow_id: 'crawler_ats_job_extraction',
        run_id: 'run-ats-2',
        workflow_run_id: 'wf-2',
        status: 'completed',
        completed_at: { seconds: 200, nanos: 0 },
        duration_ms: 2500,
        inserted_jobs: 5,
        updated_jobs: 3,
        discovered_jobs: 8,
        inserted_companies: 0,
        updated_companies: 0,
        discovered_companies: 0,
        skipped: 1,
        failed: 0,
      },
      {
        workflow_id: 'crawler_levelsfyi',
        run_id: 'run-lvl-fail',
        workflow_run_id: 'wf-1',
        status: 'failed',
        completed_at: { seconds: 150, nanos: 0 },
        duration_ms: 500,
        inserted_jobs: 0,
        updated_jobs: 0,
        discovered_jobs: 0,
        inserted_companies: 0,
        updated_companies: 0,
        discovered_companies: 0,
        skipped: 0,
        failed: 0,
        reason: 'run_failed',
      },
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
      { vendor: 'bamboohr', count: 16, careers_page_found: 14, other_outcomes: 2 },
      { vendor: 'jazzhr', count: 4, careers_page_found: 3, other_outcomes: 1 },
    ],
    supported_ats: [
      { vendor: 'ashby', count: 2 },
      { vendor: 'lever', count: 2 },
    ],
  };
  const jobDiscovery: JobDiscoverySummaryResponse = {
    generated_at: '2026-01-02T10:00:00Z',
    live_inventory: {
      open_jobs: 120,
      closed_jobs: 4,
      new_jobs_24h: 7,
      new_jobs_7d: 25,
      companies_with_open_jobs: 30,
    },
    funnel: {
      ats_resolved_companies: 42,
      ats_companies_with_open_jobs: 40,
      open_jobs: 120,
    },
    platforms: [
      { platform: 'greenhouse', open_jobs: 70 },
      { platform: 'lever', open_jobs: 50 },
    ],
    operations: {
      never_checked_companies: 17,
      due_retry_companies: 5,
      ats_companies_without_open_jobs: 2,
    },
    zero_job_ats_companies: [
      { name: 'Acme', ats_provider: 'lever', ats_slug: 'acme' },
      { name: 'Beta', ats_provider: 'greenhouse', ats_slug: 'beta' },
    ],
  };

  beforeEach(() => {
    schedulerService = jasmine.createSpyObj('AdminSchedulerService', [
      'getStatus',
      'getActivitySummary',
      'getWorkflowCumulativeJobs',
      'getLastRunWorkflowStats',
      'getHeuristicCareersSummary',
      'getJobDiscoverySummary',
      'getWorkflowRuns',
    ]);
    schedulerService.getStatus.and.returnValue(of(status));
    schedulerService.getActivitySummary.and.returnValue(of(activity));
    schedulerService.getWorkflowCumulativeJobs.and.returnValue(of(cumulative));
    schedulerService.getLastRunWorkflowStats.and.returnValue(of(lastRun));
    schedulerService.getHeuristicCareersSummary.and.returnValue(of(heuristic));
    schedulerService.getJobDiscoverySummary.and.returnValue(of(jobDiscovery));
    schedulerService.getWorkflowRuns.and.returnValue(of(workflowRuns));

    TestBed.configureTestingModule({
      imports: [AdminDashboardComponent],
      providers: [provideRouter([]), { provide: AdminSchedulerService, useValue: schedulerService }],
    });
    fixture = TestBed.createComponent(AdminDashboardComponent);
    component = fixture.componentInstance;
  });

  it('renders job discovery health inventory, funnel, platforms and zero-job companies', () => {
    fixture.detectChanges();
    expect(schedulerService.getJobDiscoverySummary).toHaveBeenCalled();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Job Discovery Health');
    expect(text).toContain('ATS discovery funnel');
    expect(text).toContain('Companies with open jobs (all sources)');
    expect(text).toContain('Live job inventory');
    expect(text).toContain('95% of ATS-resolved companies');
    expect(text).toContain('greenhouse');
    expect(text).toContain('2 of 42 ATS-resolved companies have no open jobs');
    expect(text).toContain('Acme');
    expect(text).toContain('lever/acme');
    expect(text).toContain('Never heuristic-checked');
    expect(text).toContain('How to read these metrics');
  });

  it('opens metric explanations from the info buttons', () => {
    fixture.detectChanges();
    const button = fixture.nativeElement.querySelector('button[aria-label="Explain Open jobs"]') as HTMLButtonElement;
    expect(button).toBeTruthy();
    expect(button.getAttribute('aria-expanded')).toBe('false');
    button.click();
    fixture.detectChanges();
    expect(button.getAttribute('aria-expanded')).toBe('true');
    expect(fixture.nativeElement.textContent).toContain('Current unique job documents that are not marked closed.');
    button.click();
    fixture.detectChanges();
    expect(button.getAttribute('aria-expanded')).toBe('false');
  });

  it('keeps other sections visible when job discovery health fails', () => {
    schedulerService.getJobDiscoverySummary.and.returnValue(throwError(() => new Error('mongo down')));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain("We couldn't load job discovery health.");
    expect(text).toContain('Heuristic Careers Discovery');
    expect(text).toContain('Crawler Scheduler');
  });

  it('renders empty job discovery health states', () => {
    schedulerService.getJobDiscoverySummary.and.returnValue(of({
      ...jobDiscovery,
      platforms: [],
      operations: {
        never_checked_companies: 0,
        due_retry_companies: 0,
        ats_companies_without_open_jobs: 0,
      },
      zero_job_ats_companies: [],
      funnel: {
        ats_resolved_companies: 0,
        ats_companies_with_open_jobs: 0,
        open_jobs: 0,
      },
    }));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('No open jobs recorded yet.');
    expect(text).toContain('No ATS-resolved companies yet.');
  });

  it('renders heuristic discovery stats and top missing vendors', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Heuristic Careers Discovery');
    expect(text).toContain('Heuristic-checked companies');
    expect(text).not.toContain('Tracked companies');
    expect(text).toContain('293');
    expect(text).toContain('Careers pages without supported ATS');
    expect(text).toContain('Detected unsupported vendors');
    expect(text).toContain('bamboohr');
    expect(text).toContain('16 total · 14 careers page found · 2 other outcomes');
    expect(text).toContain('Supported ATS found by heuristic');
  });

  it('renders scheduler, queues, cumulative and last-run telemetry', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(schedulerService.getActivitySummary).toHaveBeenCalled();
    expect(schedulerService.getWorkflowCumulativeJobs).toHaveBeenCalled();
    expect(schedulerService.getLastRunWorkflowStats).toHaveBeenCalled();
    expect(schedulerService.getWorkflowRuns).toHaveBeenCalledWith(undefined, 20);
    expect(text).toContain('Crawler Telemetry & Queues');
    expect(text).toContain('No pending work');
    expect(text).toContain('Cumulative Discoveries by Workflow');
    expect(text).toContain('Last Completed Run per Workflow');
    expect(text).toContain('22');
    expect(text).toContain('New 10');
    expect(text).toContain('Updated 12');
    expect(text).toContain('Recent Workflow Runs');
    expect(text).toContain('Jobs: 8 (new 5 · updated 3)');
    expect(text).toContain('Duration 2.5 s');
    expect(text).toContain('Reason: run_failed');
    expect(text).toContain('Run run-ats-2');
  });

  it('keeps telemetry visible when workflow run history fails', () => {
    schedulerService.getWorkflowRuns.and.returnValue(throwError(() => new Error('mongo down')));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain("We couldn't load recent workflow runs.");
    expect(text).toContain('Last Completed Run per Workflow');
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
    schedulerService.getWorkflowRuns.and.returnValue(of({ runs: [] }));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('No unsupported vendor hints recorded yet.');
    expect(text).toContain('No supported ATS boards found yet.');
    expect(text).toContain('No completed crawl run is available yet.');
    expect(text).toContain('No workflow run history is available yet.');
  });
});
