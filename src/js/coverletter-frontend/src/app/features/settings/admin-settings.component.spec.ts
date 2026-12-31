/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { of, throwError } from 'rxjs';
import { FeedbackService } from '../../core/services/feedback.service';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import {
  ActivitySummaryResponse,
  CrawlerSchedulerStatus,
  LastRunWorkflowStatsResponse,
  WorkflowCumulativeJobsResponse,
} from '../../shared/models/models';
import { AdminSettingsComponent } from './admin-settings.component';

describe('AdminSettingsComponent', () => {
  let fixture: ComponentFixture<AdminSettingsComponent>;
  let component: AdminSettingsComponent;
  let schedulerService: jasmine.SpyObj<AdminSchedulerService>;
  let feedbackService: jasmine.SpyObj<FeedbackService>;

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

  const baseActivitySummary: ActivitySummaryResponse = {
    identity_id: '',
    active_workflows: [],
    global_queue_depth: emptyQueueDepth,
  };

  const baseCumulativeJobs: WorkflowCumulativeJobsResponse = {
    workflows: [
      { workflow_id: 'crawler_ycombinator', discovered_jobs_cumulative: 12 },
      { workflow_id: 'crawler_hackernews', discovered_jobs_cumulative: 4 },
      { workflow_id: 'crawler_levelsfyi', discovered_jobs_cumulative: 0 },
      { workflow_id: 'crawler_4dayweek', discovered_jobs_cumulative: 0 },
      { workflow_id: 'crawler_ats_job_extraction', discovered_jobs_cumulative: 22 },
    ],
  };

  const baseLastRunStats: LastRunWorkflowStatsResponse = {
    completed_at: { seconds: 100, nanos: 0 },
    workflows: [
      { workflow_id: 'crawler_ycombinator', discovered_jobs: 0, discovered_companies: 3 },
      { workflow_id: 'crawler_ats_job_extraction', discovered_jobs: 8, discovered_companies: 0 },
    ],
  };

  const baseStatus: CrawlerSchedulerStatus = {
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

  beforeEach(() => {
    schedulerService = jasmine.createSpyObj('AdminSchedulerService', [
      'getStatus',
      'setEnabled',
      'getActivitySummary',
      'getWorkflowCumulativeJobs',
      'getLastRunWorkflowStats',
    ]);
    schedulerService.getStatus.and.returnValue(of(baseStatus));
    schedulerService.setEnabled.and.returnValue(of({ ...baseStatus, scheduled_crawl_enabled: false }));
    schedulerService.getActivitySummary.and.returnValue(of(baseActivitySummary));
    schedulerService.getWorkflowCumulativeJobs.and.returnValue(of(baseCumulativeJobs));
    schedulerService.getLastRunWorkflowStats.and.returnValue(of(baseLastRunStats));
    feedbackService = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    TestBed.configureTestingModule({
      imports: [AdminSettingsComponent],
      providers: [
        { provide: AdminSchedulerService, useValue: schedulerService },
        { provide: FeedbackService, useValue: feedbackService },
      ],
    });
    fixture = TestBed.createComponent(AdminSettingsComponent);
    component = fixture.componentInstance;
  });

  it('loads and renders live scheduler status', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(schedulerService.getStatus).toHaveBeenCalled();
    expect(text).toContain('Crawler Scheduler');
    expect(text).toContain('Enabled');
    expect(text).toContain('0 */6 * * *');
    expect(text).toContain('Active runs');
  });

  it('shows environment override and offline states', () => {
    schedulerService.getStatus.and.returnValue(of({
      ...baseStatus,
      env_enabled: false,
      effective_enabled: false,
      env_override_active: true,
    }));
    fixture.detectChanges();
    expect(component.statusLabel()).toBe('Overridden by environment');
    expect(fixture.nativeElement.textContent).toContain('CRAWLER_SCHEDULER_ENABLED=0');

    component.status = { ...baseStatus, scheduler_online: false };
    expect(component.statusLabel()).toBe('Scheduler offline');
  });

  it('shows an error with retry when loading fails', () => {
    schedulerService.getStatus.and.returnValue(throwError(() => new Error('offline')));
    fixture.detectChanges();
    expect(component.loadFailed).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Retry');
  });

  it('updates the global toggle from the server response', () => {
    fixture.detectChanges();
    component.toggleEnabled(false);
    expect(schedulerService.setEnabled).toHaveBeenCalledWith(false);
    expect(component.status?.scheduled_crawl_enabled).toBeFalse();
    expect(feedbackService.showFeedback).toHaveBeenCalled();
  });

  it('renders crawler telemetry and queue sections with workflow stats', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;

    expect(schedulerService.getActivitySummary).toHaveBeenCalled();
    expect(schedulerService.getWorkflowCumulativeJobs).toHaveBeenCalled();
    expect(schedulerService.getLastRunWorkflowStats).toHaveBeenCalled();
    expect(text).toContain('Crawler Telemetry & Queues');
    expect(text).toContain('Global Queue Backlog & Active Workflows');
    expect(text).toContain('Cumulative Discoveries by Workflow');
    expect(text).toContain('Last Completed Run per Workflow');
    expect(text).toContain('No pending work');
    expect(text).toContain('Discovered companies');
    expect(text).toContain('Discovered jobs');
    expect(text).toContain('22');
    expect(text).toContain('8');
  });

  it('renders queue counts and active workflow telemetry', () => {
    schedulerService.getActivitySummary.and.returnValue(of({
      identity_id: '',
      active_workflows: [{ workflow_id: 'crawler_4dayweek', status: 'running', message: 'Extracting jobs' }],
      global_queue_depth: {
        ...emptyQueueDepth,
        crawler_trigger: 5,
        job_scoring: 3,
      },
    }));
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;

    expect(text).toContain('Crawler triggers');
    expect(text).toContain('Job scoring');
    expect(text).toContain('5');
    expect(text).toContain('3');
    expect(text).toContain('Extracting jobs');
    expect(text).not.toContain('No pending work');
  });

  it('degrades telemetry errors without blocking the scheduler card or toggle', () => {
    schedulerService.getActivitySummary.and.returnValue(throwError(() => new Error('redis down')));
    schedulerService.getWorkflowCumulativeJobs.and.returnValue(throwError(() => new Error('mongo down')));
    schedulerService.getLastRunWorkflowStats.and.returnValue(throwError(() => new Error('redis down')));

    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;

    expect(component.loadFailed).toBeFalse();
    expect(component.status).not.toBeNull();
    expect(text).toContain('Crawler Scheduler');
    expect(text).toContain('Enabled');
    expect(text).toContain("We couldn't load queue telemetry.");
    expect(text).toContain("We couldn't load cumulative workflow counters.");
    expect(text).toContain("We couldn't load last completed run stats.");

    component.toggleEnabled(false);
    expect(schedulerService.setEnabled).toHaveBeenCalledWith(false);
  });

  it('shows an empty last-run state when no crawl has completed', () => {
    schedulerService.getLastRunWorkflowStats.and.returnValue(of({
      completed_at: null,
      workflows: [],
    }));
    fixture.detectChanges();
    expect(fixture.nativeElement.textContent).toContain('No completed crawl run is available yet.');
  });
});
