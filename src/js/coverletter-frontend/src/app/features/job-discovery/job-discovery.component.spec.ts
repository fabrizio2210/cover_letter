/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router, convertToParamMap } from '@angular/router';
import { of } from 'rxjs';

import { ApiService } from '../../core/services/api.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import { FeedbackService } from '../../core/services/feedback.service';
import { IdentityContextService } from '../../core/services/identity-context.service';
import { Identity, ScoredJobDescription } from '../../shared/models/models';
import { JobDiscoveryComponent } from './job-discovery.component';

describe('JobDiscoveryComponent identity filtering', () => {
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;
  let identityContextStub: jasmine.SpyObj<IdentityContextService>;
  let routerStub: jasmine.SpyObj<Router>;

  beforeEach(() => {
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getJobDescriptions',
      'getJobPreferenceScores',
      'getIdentities',
      'getActiveCrawls',
      'getActiveScoring',
      'getActivitySummary',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
      'subscribeToJobUpdates',
      'scoreJobDescription',
      'checkJobDescription',
      'getJobDescription',
    ]);

    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    identityContextStub = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);

    routerStub = jasmine.createSpyObj('Router', ['navigate']);

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        {
          provide: JobAlertsService,
          useValue: {
            listAlerts: () => of([]),
            createAlert: () => of({} as any),
            updateAlert: () => of({} as any),
            deleteAlert: () => of({ message: 'ok' }),
          },
        },
        {
          provide: UserSettingsService,
          useValue: { getSettings: () => of({ email: 'owner@example.com', email_verified: true }) },
        },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextStub },
        { provide: Router, useValue: routerStub },
        {
          provide: ActivatedRoute,
          useValue: {
            queryParamMap: of(convertToParamMap({})),
          },
        },
      ],
    });

    const fixture = TestBed.createComponent(JobDiscoveryComponent);
    component = fixture.componentInstance;
  });

  it('applies an alert filter through route query parameters', () => {
    component.applyAlertFilter({
      identity_id: 'identity-2',
      company_id: 'company-2',
      search: 'go',
      score_threshold: 4,
      min_preferences_met: 2,
      remote_only: true,
      hide_closed: true,
    });

    expect(identityContextStub.setSelectedIdentityId).toHaveBeenCalledWith('identity-2');
    expect(routerStub.navigate).toHaveBeenCalledWith(
      [],
      jasmine.objectContaining({
        queryParams: jasmine.objectContaining({
          identityId: 'identity-2',
          companyId: 'company-2',
          search: 'go',
          score_threshold: 4,
          min_preferences_met: 2,
          remote_only: 'true',
          hide_closed: 'true',
          page: 1,
        }),
        queryParamsHandling: 'merge',
      }),
    );
  });

  it('keeps unscored jobs visible when score is missing', () => {
    const identity: Identity = {
      id: 'identity-1',
      identity: 'platform-eng',
    };

    const unscoredJob = {
      id: 'job-1',
      title: 'Backend Engineer',
      description: 'Role description',
      location: 'Remote',
      platform: '4dayweek',
      external_job_id: 'ext-1',
      source_url: 'https://example.com/job-1',
      score: null,
    } as ScoredJobDescription;

    component.identities = [identity];
    component.selectedIdentityId = identity.id;

    const matches = (component as any).matchesIdentity(unscoredJob);
    expect(matches).toBeTrue();
  });

  it('keeps unscored jobs visible even when legacy company field metadata exists', () => {
    const identity: Identity = {
      id: 'identity-1',
      identity: 'platform-eng',
    };

    const unscoredJob = {
      id: 'job-2',
      title: 'Data Scientist',
      description: 'Role description',
      location: 'Remote',
      platform: '4dayweek',
      external_job_id: 'ext-2',
      source_url: 'https://example.com/job-2',
      score: null,
      company_info: {
        id: 'company-1',
        name: 'Example',
      },
    } as ScoredJobDescription;

    component.identities = [identity];
    component.selectedIdentityId = identity.id;

    const matches = (component as any).matchesIdentity(unscoredJob);
    expect(matches).toBeTrue();
  });

  it('keeps jobs visible when score belongs to selected identity', () => {
    const identity: Identity = {
      id: 'identity-1',
      identity: 'platform-eng',
    };

    const scoredJob = {
      id: 'job-3',
      title: 'Senior Engineer',
      description: 'Role description',
      location: 'Remote',
      platform: '4dayweek',
      external_job_id: 'ext-3',
      source_url: 'https://example.com/job-3',
      score: {
        id: 'score-1',
        job_id: 'job-3',
        identity_id: identity.id,
        preference_scores: [],
        weighted_score: 4,
      },
    } as ScoredJobDescription;

    component.identities = [identity];
    component.selectedIdentityId = identity.id;

    const matches = (component as any).matchesIdentity(scoredJob);
    expect(matches).toBeTrue();
  });

  it('rerankVisibleJobs sends selected identity_id in scoring requests', () => {
    const selectedIdentityId = 'identity-1';
    component.selectedIdentityId = selectedIdentityId;
    component.jobs = [
      {
        id: 'job-1',
        title: 'Platform Engineer',
        description: 'Role description',
        location: 'Remote',
        platform: 'ashby',
        external_job_id: 'ext-1',
        source_url: 'https://example.com/job-1',
        score: {
          id: 'score-1',
          job_id: 'job-1',
          identity_id: selectedIdentityId,
          preference_scores: [],
          weighted_score: 4,
        },
      } as ScoredJobDescription,
    ];
    apiServiceSpy.scoreJobDescription.and.returnValue(of({ message: 'queued' }));

    component.rerankVisibleJobs();

    expect(apiServiceSpy.scoreJobDescription).toHaveBeenCalledWith('job-1', selectedIdentityId);
  });

  it('rerankVisibleJobs requires selected identity before queueing', () => {
    component.selectedIdentityId = '';
    component.jobs = [
      {
        id: 'job-2',
        title: 'Backend Engineer',
        description: 'Role description',
        location: 'Remote',
        platform: 'ashby',
        external_job_id: 'ext-2',
        source_url: 'https://example.com/job-2',
      } as ScoredJobDescription,
    ];

    component.rerankVisibleJobs();

    expect(apiServiceSpy.scoreJobDescription).not.toHaveBeenCalled();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Select a Job Profile before re-scoring.', true);
  });

  it('rerankSingleJob sends selected identity_id in scoring requests', () => {
    const selectedIdentityId = 'identity-2';
    component.selectedIdentityId = selectedIdentityId;
    apiServiceSpy.scoreJobDescription.and.returnValue(of({ message: 'queued' }));
    const job = {
      id: 'job-3',
      title: 'SRE',
      description: 'Role description',
      location: 'Remote',
      platform: 'greenhouse',
      external_job_id: 'ext-3',
      source_url: 'https://example.com/job-3',
    } as ScoredJobDescription;

    component.rerankSingleJob(job);

    expect(apiServiceSpy.scoreJobDescription).toHaveBeenCalledWith('job-3', selectedIdentityId);
  });

  it('rerankSingleJob requires selected identity before queueing', () => {
    component.selectedIdentityId = '';
    const job = {
      id: 'job-4',
      title: 'Data Engineer',
      description: 'Role description',
      location: 'Remote',
      platform: 'lever',
      external_job_id: 'ext-4',
      source_url: 'https://example.com/job-4',
    } as ScoredJobDescription;

    component.rerankSingleJob(job);

    expect(apiServiceSpy.scoreJobDescription).not.toHaveBeenCalled();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Select a Job Profile before re-scoring.', true);
  });
});

describe('JobDiscoveryComponent refreshJobsOnTerminalProgress', () => {
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;

  beforeEach(() => {
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getJobDescriptions',
      'getJobPreferenceScores',
      'getIdentities',
      'getActiveCrawls',
      'getActiveScoring',
      'getActivitySummary',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
      'subscribeToJobUpdates',
      'scoreJobDescription',
      'checkJobDescription',
      'getJobDescription',
    ]);

    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    const identityContextStub = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);

    const routerStub = jasmine.createSpyObj('Router', ['navigate']);

    apiServiceSpy.getJobDescriptions.and.returnValue(of({
      items: [],
      page: 1,
      page_size: 25,
      total_count: 0,
      total_pages: 0,
      has_next_page: false,
      has_prev_page: false,
    }));
    apiServiceSpy.getJobPreferenceScores.and.returnValue(of([]));
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.getActivitySummary.and.returnValue(of({
      active_workflows: [],
      global_queue_depth: {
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
      },
    } as any));
    apiServiceSpy.subscribeToCrawlProgress.and.returnValue(of());
    apiServiceSpy.subscribeToScoringProgress.and.returnValue(of());
    apiServiceSpy.subscribeToJobUpdates.and.returnValue(of());
    identityContextStub.ensureValidIdentityId.and.returnValue('identity-1');

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        {
          provide: JobAlertsService,
          useValue: {
            listAlerts: () => of([]),
            createAlert: () => of({} as any),
            updateAlert: () => of({} as any),
            deleteAlert: () => of({ message: 'ok' }),
          },
        },
        {
          provide: UserSettingsService,
          useValue: { getSettings: () => of({ email: 'owner@example.com', email_verified: true }) },
        },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextStub },
        { provide: Router, useValue: routerStub },
        {
          provide: ActivatedRoute,
          useValue: {
            queryParamMap: of(convertToParamMap({})),
          },
        },
      ],
    });

    const fixture = TestBed.createComponent(JobDiscoveryComponent);
    component = fixture.componentInstance;
    component.selectedIdentityId = 'identity-1';
  });

  it('scoring completion reloads job descriptions with embedded scores', () => {
    apiServiceSpy.getJobPreferenceScores.calls.reset();
    apiServiceSpy.getJobDescriptions.calls.reset();

    (component as any).refreshJobsOnTerminalProgress('scoring', 'identity-1', 'run-1', 'completed');

    expect(apiServiceSpy.getJobDescriptions).toHaveBeenCalledTimes(1);
    expect(apiServiceSpy.getJobPreferenceScores).not.toHaveBeenCalled();
  });

  it('crawl completion triggers full loadData', () => {
    apiServiceSpy.getJobDescriptions.calls.reset();
    apiServiceSpy.getJobPreferenceScores.calls.reset();

    (component as any).refreshJobsOnTerminalProgress('crawl', 'identity-1', 'run-2', 'completed');

    expect(apiServiceSpy.getJobDescriptions).toHaveBeenCalled();
  });

  it('retirement-check crawl completion does not trigger full loadData', () => {
    apiServiceSpy.getJobDescriptions.calls.reset();
    apiServiceSpy.getJobPreferenceScores.calls.reset();

    (component as any).refreshJobsOnTerminalProgress(
      'crawl',
      'identity-1',
      'run-2',
      'completed',
      'enrichment_retiring_jobs',
    );

    expect(apiServiceSpy.getJobDescriptions).not.toHaveBeenCalled();
    expect(apiServiceSpy.getJobPreferenceScores).not.toHaveBeenCalled();
  });

  it('scoring completion is deduplicated for the same run_id', () => {
    apiServiceSpy.getJobDescriptions.calls.reset();

    (component as any).refreshJobsOnTerminalProgress('scoring', 'identity-1', 'run-3', 'completed');
    (component as any).refreshJobsOnTerminalProgress('scoring', 'identity-1', 'run-3', 'completed');

    expect(apiServiceSpy.getJobDescriptions).toHaveBeenCalledTimes(1);
  });

  it('shows plain-English profile-scoped search status', () => {
    component.identities = [{ id: 'identity-1', identity: 'platform-eng', name: 'Platform Engineer' }];
    component.selectedIdentityId = 'identity-1';

    expect(component.searchStatusLabel).toBe('Ready');
    expect(component.selectedIdentityHasActiveProgress).toBeFalse();

    (component as any).setCrawlSnapshots([{
      run_id: 'run-1',
      identity_id: 'identity-1',
      status: 'running',
      workflow: 'crawler_4dayweek',
      workflow_id: 'crawler_4dayweek',
      estimated_total: 10,
      completed: 2,
      percent: 20,
      updated_at: { seconds: 10, nanos: 0 },
    }]);

    expect(component.searchStatusLabel).toBe('Active');
    expect(component.selectedIdentityHasActiveProgress).toBeTrue();
    expect(component.activeIdentityName).toBe('Platform Engineer');
  });

  it('does not treat enrichment_retiring_jobs as an active crawl blocker', () => {
    component.selectedIdentityId = 'identity-1';
    (component as any).setCrawlSnapshots([
      {
        run_id: 'run-enrichment',
        identity_id: 'identity-1',
        status: 'running',
        workflow_id: 'enrichment_retiring_jobs',
        workflow: 'enrichment_retiring_jobs',
        message: 'Checking stale jobs',
        estimated_total: 1,
        completed: 0,
        percent: 0,
        updated_at: { seconds: 10, nanos: 0 },
      },
    ]);

    expect(component.selectedIdentityHasActiveCrawl).toBeFalse();
  });

  it('reloadSingleJob updates only the targeted job entry', () => {
    component.rawJobs = [
      {
        id: 'job-1',
        title: 'Old title',
        description: 'Old description',
        location: 'Remote',
        platform: 'ashby',
        external_job_id: 'ext-1',
        source_url: 'https://example.com/job-1',
      } as any,
      {
        id: 'job-2',
        title: 'Second job',
        description: 'Desc',
        location: 'Remote',
        platform: 'ashby',
        external_job_id: 'ext-2',
        source_url: 'https://example.com/job-2',
      } as any,
    ];
    apiServiceSpy.getJobDescription.and.returnValue(of({
      id: 'job-1',
      title: 'Updated title',
      description: 'Updated description',
      location: 'Remote',
      platform: 'ashby',
      external_job_id: 'ext-1',
      source_url: 'https://example.com/job-1',
    } as any));

    (component as any).reloadSingleJob('job-1');

    expect(component.rawJobs.length).toBe(2);
    expect(component.rawJobs[0].id).toBe('job-1');
    expect(component.rawJobs[0].title).toBe('Updated title');
    expect(component.rawJobs[1].id).toBe('job-2');
    expect(component.rawJobs[1].title).toBe('Second job');
  });
});

describe('JobDiscoveryComponent preferences met filter', () => {
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let routerSpy: jasmine.SpyObj<Router>;

  beforeEach(() => {
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getJobDescriptions',
      'getJobPreferenceScores',
      'getIdentities',
      'getActiveCrawls',
      'getActiveScoring',
      'getActivitySummary',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
      'subscribeToJobUpdates',
      'scoreJobDescription',
      'checkJobDescription',
      'getJobDescription',
    ]);
    routerSpy = jasmine.createSpyObj('Router', ['navigate']);

    const feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);
    const identityContextStub = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);
    identityContextStub.getSelectedIdentityId.and.returnValue('');
    identityContextStub.ensureValidIdentityId.and.returnValue('');

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        {
          provide: JobAlertsService,
          useValue: {
            listAlerts: () => of([]),
            createAlert: () => of({} as any),
            updateAlert: () => of({} as any),
            deleteAlert: () => of({ message: 'ok' }),
          },
        },
        {
          provide: UserSettingsService,
          useValue: { getSettings: () => of({ email: 'owner@example.com', email_verified: true }) },
        },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextStub },
        { provide: Router, useValue: routerSpy },
        {
          provide: ActivatedRoute,
          useValue: {
            queryParamMap: of(convertToParamMap({})),
          },
        },
      ],
    });

    const fixture = TestBed.createComponent(JobDiscoveryComponent);
    component = fixture.componentInstance;
  });

  it('counts non-N/A preferences and formats the badge', () => {
    const score = {
      id: 'score-1',
      job_id: 'job-1',
      identity_id: 'identity-1',
      preference_scores: [
        { preference_key: 'a', score: 5, score_available: true },
        { preference_key: 'b', score: 0, score_available: false },
        { preference_key: 'c', score: 3 },
      ],
    };

    expect(component.getMetPreferencesCount(score as any)).toBe(2);
    expect(component.getTotalPreferencesCount(score as any)).toBe(3);
    expect(component.formatPreferencesMet(score as any)).toBe('2/3 prefs');
  });

  it('derives maxPreferencesMet from enabled identity preferences', () => {
    component.identities = [
      {
        id: 'identity-1',
        identity: 'platform-eng',
        preferences: [
          { key: 'a', weight: 1, enabled: true },
          { key: 'b', weight: 1, enabled: true },
          { key: 'c', weight: 1, enabled: false },
        ],
      },
    ];
    component.selectedIdentityId = 'identity-1';

    expect(component.maxPreferencesMet).toBe(2);
    expect(component.minPreferencesPresetValues).toEqual([0, 1, 2]);
  });

  it('updates min_preferences_met route query param and clamps to max', () => {
    component.identities = [
      {
        id: 'identity-1',
        identity: 'platform-eng',
        preferences: [
          { key: 'a', weight: 1, enabled: true },
          { key: 'b', weight: 1, enabled: true },
        ],
      },
    ];
    component.selectedIdentityId = 'identity-1';

    component.updateMinPreferencesMet(5);

    expect(component.minPreferencesMet).toBe(2);
    expect(routerSpy.navigate).toHaveBeenCalledWith([], jasmine.objectContaining({
      queryParams: { page: 1, min_preferences_met: 2 },
      queryParamsHandling: 'merge',
    }));

    routerSpy.navigate.calls.reset();
    component.setMinPreferencesMetPreset(0);

    expect(component.minPreferencesMet).toBe(0);
    expect(routerSpy.navigate).toHaveBeenCalledWith([], jasmine.objectContaining({
      queryParams: { page: 1, min_preferences_met: null },
      queryParamsHandling: 'merge',
    }));
  });

  it('passes minPreferencesMet to getJobDescriptions when set', () => {
    apiServiceSpy.getJobDescriptions.and.returnValue(of({
      items: [],
      page: 1,
      page_size: 25,
      total_count: 0,
      total_pages: 0,
      has_next_page: false,
      has_prev_page: false,
    }));
    apiServiceSpy.getJobPreferenceScores.and.returnValue(of([]));
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.getActivitySummary.and.returnValue(of({} as any));

    component.selectedIdentityId = 'identity-1';
    component.minPreferencesMet = 2;
    component.loadData();

    expect(apiServiceSpy.getJobDescriptions).toHaveBeenCalledWith(jasmine.objectContaining({
      minPreferencesMet: 2,
    }));
  });

  it('uses embedded scores from job-descriptions without fetching all preference scores', () => {
    const embeddedScore = {
      id: 'score-1',
      job_id: 'job-1',
      identity_id: 'identity-1',
      weighted_score: 4.5,
      scoring_status: 'scored',
      preference_scores: [
        { preference_key: 'remote', score: 5, score_available: true },
      ],
    };
    apiServiceSpy.getJobDescriptions.and.returnValue(of({
      items: [{
        id: 'job-1',
        title: 'Engineer',
        description: 'desc',
        location: 'Remote',
        platform: 'lever',
        external_job_id: 'ext-1',
        source_url: 'https://example.com/1',
        score: embeddedScore,
      }],
      page: 1,
      page_size: 25,
      total_count: 1,
      total_pages: 1,
      has_next_page: false,
      has_prev_page: false,
    }));
    apiServiceSpy.getJobPreferenceScores.and.returnValue(of([]));
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.getActivitySummary.and.returnValue(of({} as any));

    component.selectedIdentityId = 'identity-1';
    component.loadData();

    expect(apiServiceSpy.getJobPreferenceScores).not.toHaveBeenCalled();
    expect(component.jobs.length).toBe(1);
    expect(component.jobs[0].score?.weighted_score).toBe(4.5);
    expect(component.getMetPreferencesCount(component.jobs[0].score)).toBe(1);
  });
});

describe('JobDiscoveryComponent source URL display', () => {
  let fixture: ComponentFixture<JobDiscoveryComponent>;
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;

  function renderSelectedJobWithSource(sourceUrl: string): void {
    fixture.detectChanges();

    component.loading = false;
    component.jobs = [
      {
        id: 'job-source-1',
        title: 'Platform Engineer',
        description: 'Build platform services',
        location: 'Remote',
        platform: 'ashby',
        external_job_id: 'ext-source-1',
        source_url: sourceUrl,
      } as ScoredJobDescription,
    ];
    component.selectedJobId = 'job-source-1';
    fixture.detectChanges();
  }

  beforeEach(() => {
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getJobDescriptions',
      'getJobPreferenceScores',
      'getIdentities',
      'getActiveCrawls',
      'getActiveScoring',
      'getActivitySummary',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
      'subscribeToJobUpdates',
      'scoreJobDescription',
      'checkJobDescription',
      'getJobDescription',
    ]);

    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    const identityContextStub = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);
    identityContextStub.getSelectedIdentityId.and.returnValue('');
    identityContextStub.ensureValidIdentityId.and.returnValue('');

    apiServiceSpy.getJobDescriptions.and.returnValue(of({
      items: [],
      page: 1,
      page_size: 25,
      total_count: 0,
      total_pages: 0,
      has_next_page: false,
      has_prev_page: false,
    }));
    apiServiceSpy.getJobPreferenceScores.and.returnValue(of([]));
    apiServiceSpy.getIdentities.and.returnValue(of([] as Identity[]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.getActivitySummary.and.returnValue(of({
      active_workflows: [],
      global_queue_depth: {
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
      },
    } as any));
    apiServiceSpy.subscribeToCrawlProgress.and.returnValue(of());
    apiServiceSpy.subscribeToScoringProgress.and.returnValue(of());
    apiServiceSpy.subscribeToJobUpdates.and.returnValue(of());
    apiServiceSpy.checkJobDescription.and.returnValue(of({} as any));

    const routerStub = jasmine.createSpyObj('Router', ['navigate']);

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        {
          provide: JobAlertsService,
          useValue: {
            listAlerts: () => of([]),
            createAlert: () => of({} as any),
            updateAlert: () => of({} as any),
            deleteAlert: () => of({ message: 'ok' }),
          },
        },
        {
          provide: UserSettingsService,
          useValue: { getSettings: () => of({ email: 'owner@example.com', email_verified: true }) },
        },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextStub },
        { provide: Router, useValue: routerStub },
        {
          provide: ActivatedRoute,
          useValue: {
            queryParamMap: of(convertToParamMap({})),
          },
        },
      ],
    });

    fixture = TestBed.createComponent(JobDiscoveryComponent);
    component = fixture.componentInstance;
  });

  it('renders an external source link when source_url is valid', () => {
    renderSelectedJobWithSource('https://example.com/jobs/123');

    const sourceLink = fixture.nativeElement.querySelector('.details-source-link') as HTMLAnchorElement | null;
    expect(sourceLink).not.toBeNull();
    expect(sourceLink?.getAttribute('href')).toBe('https://example.com/jobs/123');
    expect(sourceLink?.getAttribute('target')).toBe('_blank');
    expect(sourceLink?.getAttribute('rel')).toContain('noopener');
  });

  it('shows fallback text when source_url is missing', () => {
    renderSelectedJobWithSource('');

    const sourceLink = fixture.nativeElement.querySelector('.details-source-link');
    const fallback = fixture.nativeElement.querySelector('.details-source-empty') as HTMLElement | null;

    expect(sourceLink).toBeNull();
    expect(fallback?.textContent || '').toContain('Source URL not available for this job.');
  });
});

describe('JobDiscoveryComponent external-user UX', () => {
  let fixture: ComponentFixture<JobDiscoveryComponent>;
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;
  let identityContextStub: jasmine.SpyObj<IdentityContextService>;
  let routerStub: jasmine.SpyObj<Router>;

  const emptyPage = {
    items: [],
    page: 1,
    page_size: 25,
    total_count: 0,
    total_pages: 0,
    has_next_page: false,
    has_prev_page: false,
  };

  beforeEach(() => {
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getJobDescriptions',
      'getJobPreferenceScores',
      'getIdentities',
      'getActiveCrawls',
      'getActiveScoring',
      'getActivitySummary',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
      'subscribeToJobUpdates',
      'scoreJobDescription',
      'checkJobDescription',
      'getJobDescription',
    ]);
    apiServiceSpy.getJobDescriptions.and.returnValue(of(emptyPage));
    apiServiceSpy.getJobPreferenceScores.and.returnValue(of([]));
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.subscribeToCrawlProgress.and.returnValue(of());
    apiServiceSpy.subscribeToScoringProgress.and.returnValue(of());
    apiServiceSpy.subscribeToJobUpdates.and.returnValue(of());
    apiServiceSpy.scoreJobDescription.and.returnValue(of({ message: 'queued' }));
    apiServiceSpy.checkJobDescription.and.returnValue(of({ message: 'ok' }));
    apiServiceSpy.getJobDescription.and.returnValue(of({} as any));

    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);
    identityContextStub = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);
    identityContextStub.getSelectedIdentityId.and.returnValue('');
    identityContextStub.ensureValidIdentityId.and.callFake((ids: string[]) => ids[0] || '');

    routerStub = jasmine.createSpyObj('Router', ['navigate', 'createUrlTree', 'serializeUrl']);
    routerStub.navigate.and.returnValue(Promise.resolve(true));
    routerStub.createUrlTree.and.returnValue({} as any);
    routerStub.serializeUrl.and.returnValue('/dashboard/identities');

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        {
          provide: JobAlertsService,
          useValue: {
            listAlerts: () => of([]),
            createAlert: () => of({} as any),
            updateAlert: () => of({} as any),
            deleteAlert: () => of({ message: 'ok' }),
          },
        },
        {
          provide: UserSettingsService,
          useValue: { getSettings: () => of({ email: 'owner@example.com', email_verified: true }) },
        },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextStub },
        { provide: Router, useValue: routerStub },
        {
          provide: ActivatedRoute,
          useValue: {
            queryParamMap: of(convertToParamMap({})),
          },
        },
      ],
    });
  });

  function createFixture(): void {
    fixture = TestBed.createComponent(JobDiscoveryComponent);
    component = fixture.componentInstance;
  }

  it('shows a cold-start empty state with a Job Profiles CTA when there are no profiles', () => {
    createFixture();
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Create a Job Profile first');
    expect(text).not.toContain('No jobs match the current filters.');
    const cta = fixture.nativeElement.querySelector('.onboarding-empty-state a') as HTMLAnchorElement | null;
    expect(cta).not.toBeNull();
    expect(cta?.getAttribute('href')).toBe('/dashboard/identities');
  });

  it('removes dead controls, global queue backlog, and raw workflow IDs', () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend-engineer', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    createFixture();
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).not.toContain('Filter Options');
    expect(text).not.toContain('AI Skill Gap Analysis');
    expect(text).not.toContain('Global Queue Backlog');
    expect(text).not.toContain('crawler_');
    expect(text).toContain('Search Status');
    expect(text).toContain('Job Profile');
    expect(text).toContain('Find Jobs');
    expect(text).toContain('Re-score Jobs');
    const findJobsButton = fixture.nativeElement.querySelector('[data-tour="find-jobs-btn"]') as HTMLElement | null;
    expect(findJobsButton).not.toBeNull();
    expect(findJobsButton?.textContent).toContain('Find Jobs');
  });

  it('selects a deep-linked job from the jobId query param', () => {
    TestBed.overrideProvider(ActivatedRoute, {
      useValue: { queryParamMap: of(convertToParamMap({ jobId: 'job-42', identityId: 'identity-1' })) },
    });
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend-engineer', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    apiServiceSpy.getJobDescriptions.and.returnValue(of({
      items: [
        {
          id: 'job-1',
          title: 'Other Role',
          description: 'Other',
          location: 'Remote',
          platform: 'ashby',
          external_job_id: 'ext-1',
          source_url: 'https://example.com/1',
        },
        {
          id: 'job-42',
          title: 'Deep Linked Role',
          description: 'Deep link description',
          location: 'Remote',
          platform: 'ashby',
          external_job_id: 'ext-42',
          source_url: 'https://example.com/42',
        },
      ],
      page: 1,
      page_size: 25,
      total_count: 2,
      total_pages: 1,
      has_next_page: false,
      has_prev_page: false,
    }));

    createFixture();
    fixture.detectChanges();

    expect(component.selectedJobId).toBe('job-42');
    expect(component.detailsOpen).toBeTrue();
    const detailsTitle = fixture.nativeElement.querySelector('.details-title') as HTMLElement | null;
    expect(detailsTitle?.textContent).toContain('Deep Linked Role');
    const detailsPanel = fixture.nativeElement.querySelector('.company-details') as HTMLElement | null;
    expect(detailsPanel?.classList.contains('is-open')).toBeTrue();
  });

  it('renders active plain-English search status for the selected profile', () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend-engineer', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([{
      run_id: 'run-1',
      identity_id: 'identity-1',
      status: 'running',
      workflow: 'crawler_4dayweek',
      workflow_id: 'crawler_4dayweek',
      estimated_total: 10,
      completed: 4,
      percent: 40,
      updated_at: { seconds: 10, nanos: 0 },
    }]));

    createFixture();
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Finding jobs… AI scoring runs automatically');
    expect(text).toContain('Finding Jobs…');
    expect(text).not.toContain('crawler_4dayweek');
  });

  it('opens and closes the compact filter sheet and counts active filters', () => {
    createFixture();
    fixture.detectChanges();

    component.scoreThreshold = 3;
    component.remoteOnly = true;
    fixture.detectChanges();

    expect(component.activeFilterCount).toBe(2);
    const mobileFiltersButton = fixture.nativeElement.querySelector('.mobile-filters-btn') as HTMLButtonElement | null;
    expect(mobileFiltersButton).not.toBeNull();

    component.openFilters();
    fixture.detectChanges();

    expect(component.filtersOpen).toBeTrue();
    expect(fixture.nativeElement.querySelector('.insights-panel')?.classList.contains('is-open')).toBeTrue();
    expect(fixture.nativeElement.querySelector('.filter-count-badge')?.textContent).toContain('2');

    component.onEscapeKey();
    fixture.detectChanges();

    expect(component.filtersOpen).toBeFalse();
    expect(fixture.nativeElement.querySelector('.insights-panel')?.classList.contains('is-open')).toBeFalse();
  });

  it('opens the job details sheet on selection and closes it explicitly', () => {
    createFixture();
    fixture.detectChanges();
    const job = {
      id: 'job-sheet-1',
      title: 'Platform Engineer',
      description: 'Build platform services',
      location: 'Remote',
      platform: 'ashby',
    } as ScoredJobDescription;
    component.jobs = [job];
    component.selectedJobId = job.id;
    fixture.detectChanges();

    component.selectJob(job);
    fixture.detectChanges();

    expect(component.detailsOpen).toBeTrue();
    expect(fixture.nativeElement.querySelector('.company-details')?.classList.contains('is-open')).toBeTrue();

    component.closeDetails();
    fixture.detectChanges();

    expect(component.detailsOpen).toBeFalse();
    expect(fixture.nativeElement.querySelector('.company-details')?.classList.contains('is-open')).toBeFalse();
  });

  it('closes the details sheet when the selected job is hidden', () => {
    createFixture();
    fixture.detectChanges();
    const firstJob = {
      id: 'job-sheet-1',
      title: 'Platform Engineer',
      description: 'Build platform services',
      location: 'Remote',
      platform: 'ashby',
    } as ScoredJobDescription;
    const secondJob = {
      id: 'job-sheet-2',
      title: 'Backend Engineer',
      description: 'Build backend services',
      location: 'Remote',
      platform: 'greenhouse',
    } as ScoredJobDescription;
    component.jobs = [firstJob, secondJob];
    component.selectedJobId = firstJob.id;
    fixture.detectChanges();
    component.selectJob(firstJob);
    fixture.detectChanges();

    component.markAsNotInterested(firstJob);
    fixture.detectChanges();

    expect(component.detailsOpen).toBeFalse();
    expect(component.selectedJobId).toBe(secondJob.id);
  });

  it('resets compact filters through route query parameters', () => {
    createFixture();
    fixture.detectChanges();

    component.scoreThreshold = 4;
    component.minPreferencesMet = 2;
    component.remoteOnly = true;
    component.hideClosed = true;
    component.selectedCompanyId = 'company-1';
    component.resetFilters();

    expect(routerStub.navigate).toHaveBeenCalledWith(
      [],
      jasmine.objectContaining({
        queryParams: jasmine.objectContaining({
          page: 1,
          score_threshold: null,
          min_preferences_met: null,
          remote_only: null,
          hide_closed: null,
          companyId: null,
          companyName: null,
        }),
        queryParamsHandling: 'merge',
      }),
    );
    expect(component.activeFilterCount).toBe(0);
  });
});

