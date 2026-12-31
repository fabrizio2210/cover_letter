/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router, provideRouter } from '@angular/router';
import { Subject, of } from 'rxjs';
import { ApiService } from '../../core/services/api.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import { DashboardOverviewComponent } from './dashboard-overview.component';
import { CrawlProgress, Identity, JobAlert, ScoredJobDescription } from '../../shared/models/models';

describe('DashboardOverviewComponent', () => {
  let fixture: ComponentFixture<DashboardOverviewComponent>;
  let component: DashboardOverviewComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let jobAlertsServiceSpy: jasmine.SpyObj<JobAlertsService>;
  let router: Router;

  const scoredJob: ScoredJobDescription = {
    id: 'job-1',
    title: 'Senior Backend Engineer',
    description: 'Build things',
    location: 'Remote',
    platform: 'ashby',
    external_job_id: 'ext-1',
    source_url: 'https://example.com/job-1',
    company_name: 'Acme Corp',
    score: {
      id: 'score-1',
      job_id: 'job-1',
      identity_id: 'identity-1',
      preference_scores: [],
      weighted_score: 4.6,
      weighted_score_available: true,
      scoring_status: 'scored',
    },
  };

  beforeEach(() => {
    localStorage.clear();
    apiServiceSpy = jasmine.createSpyObj('ApiService', [
      'getIdentities',
      'getTotalJobsScrapedCount',
      'getTopScoredJobsCount',
      'getTopScoredJobs',
      'getActiveCrawls',
      'getActiveScoring',
      'subscribeToCrawlProgress',
      'subscribeToScoringProgress',
    ]);
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    apiServiceSpy.getTotalJobsScrapedCount.and.returnValue(Promise.resolve(0));
    apiServiceSpy.getTopScoredJobsCount.and.returnValue(Promise.resolve(0));
    apiServiceSpy.getTopScoredJobs.and.returnValue(Promise.resolve([]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([]));
    apiServiceSpy.getActiveScoring.and.returnValue(of([]));
    apiServiceSpy.subscribeToCrawlProgress.and.returnValue(of());
    apiServiceSpy.subscribeToScoringProgress.and.returnValue(of());

    jobAlertsServiceSpy = jasmine.createSpyObj('JobAlertsService', ['listAlerts']);
    jobAlertsServiceSpy.listAlerts.and.returnValue(of([]));

    TestBed.configureTestingModule({
      imports: [DashboardOverviewComponent],
      providers: [
        provideRouter([]),
        { provide: ApiService, useValue: apiServiceSpy },
        { provide: JobAlertsService, useValue: jobAlertsServiceSpy },
      ],
    });

    router = TestBed.inject(Router);
    spyOn(router, 'navigate').and.returnValue(Promise.resolve(true));

    fixture = TestBed.createComponent(DashboardOverviewComponent);
    component = fixture.componentInstance;
  });

  async function render(): Promise<void> {
    fixture.detectChanges();
    await fixture.whenStable();
    fixture.detectChanges();
  }

  it('renders user-focused summary cards without internal telemetry', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([{ id: 'identity-1', identity: 'backend', roles: ['Backend Engineer'] }]));
    apiServiceSpy.getTotalJobsScrapedCount.and.returnValue(Promise.resolve(12));
    apiServiceSpy.getTopScoredJobsCount.and.returnValue(Promise.resolve(4));
    apiServiceSpy.getTopScoredJobs.and.returnValue(Promise.resolve([scoredJob]));

    await render();
    const text = fixture.nativeElement.textContent as string;

    expect(text).toContain('Job Profiles');
    expect(text).toContain('Jobs Analyzed');
    expect(text).toContain('Top Matches');
    expect(text).toContain('12');
    expect(text).toContain('4');
    expect(text).not.toContain('Global Queue Backlog');
    expect(text).not.toContain('Cumulative Discoveries by Workflow');
    expect(text).not.toContain('Last Completed Run per Workflow');
    expect(text).not.toContain('crawler_');
    expect(text).not.toContain('Total Jobs Scraped');
  });

  it('tracks Getting Started checklist completion from real state', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend', roles: [] } as Identity,
    ]));
    await render();

    expect(component.hasProfileStepComplete).toBeFalse();
    expect(component.hasSearchStepComplete).toBeFalse();
    expect(component.hasAlertStepComplete).toBeFalse();
    expect(component.showGettingStarted).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Create a Job Profile');
    expect(fixture.nativeElement.textContent).toContain('Run your first job search');
    expect(fixture.nativeElement.textContent).toContain('optional');

    component.identities = [{ id: 'identity-1', identity: 'backend', roles: ['Backend Engineer'] }];
    expect(component.hasProfileStepComplete).toBeTrue();

    component.savedAlerts = [{ id: 'alert-1', name: 'Alert' } as JobAlert];
    expect(component.hasAlertStepComplete).toBeTrue();

    component.totalJobsScrapedCount = 3;
    expect(component.hasSearchStepComplete).toBeTrue();
    expect(component.showGettingStarted).toBeFalse();
  });

  it('does not flash the Getting Started checklist while initial state is loading', async () => {
    const identities$ = new Subject<Identity[]>();
    const crawls$ = new Subject<CrawlProgress[]>();
    let resolveTotal: (value: number) => void = () => {};
    const totalPromise = new Promise<number>((resolve) => {
      resolveTotal = resolve;
    });
    apiServiceSpy.getIdentities.and.returnValue(identities$);
    apiServiceSpy.getActiveCrawls.and.returnValue(crawls$);
    apiServiceSpy.getTotalJobsScrapedCount.and.returnValue(totalPromise);

    fixture.detectChanges();
    fixture.detectChanges();

    expect(component.showGettingStarted).toBeFalse();
    expect(fixture.nativeElement.querySelector('.getting-started-section')).toBeNull();

    identities$.next([{ id: 'identity-1', identity: 'backend', roles: ['Backend Engineer'] }]);
    crawls$.next([]);
    resolveTotal(5);
    await fixture.whenStable();
    fixture.detectChanges();

    expect(component.showGettingStarted).toBeFalse();
    expect(fixture.nativeElement.querySelector('.getting-started-section')).toBeNull();
  });

  it('shows the Getting Started checklist once initial state resolves as incomplete', async () => {
    const identities$ = new Subject<Identity[]>();
    apiServiceSpy.getIdentities.and.returnValue(identities$);
    const totalPromise = Promise.resolve(0);
    apiServiceSpy.getTotalJobsScrapedCount.and.returnValue(totalPromise);

    fixture.detectChanges();
    fixture.detectChanges();
    expect(component.showGettingStarted).toBeFalse();
    expect(fixture.nativeElement.querySelector('.getting-started-section')).toBeNull();

    identities$.next([]);
    await fixture.whenStable();
    fixture.detectChanges();

    expect(component.showGettingStarted).toBeTrue();
    expect(fixture.nativeElement.querySelector('.getting-started-section')).not.toBeNull();
  });

  it('treats an active crawl as a completed search step', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    apiServiceSpy.getActiveCrawls.and.returnValue(of([{
      run_id: 'run-1',
      identity_id: 'identity-1',
      status: 'running',
      workflow: 'crawler_4dayweek',
      workflow_id: 'crawler_4dayweek',
      estimated_total: 10,
      completed: 1,
      percent: 10,
      updated_at: { seconds: 10, nanos: 0 },
    }]));

    await render();

    expect(component.hasSearchStepComplete).toBeTrue();
    expect(component.hasActiveSearch).toBeTrue();
    expect(component.searchStatusLine).toContain('Finding and scoring jobs for Backend Engineer');
    expect(component.showGettingStarted).toBeFalse();
  });

  it('hides the checklist when dismissed and persists dismissal per user', async () => {
    const token = `header.${btoa(JSON.stringify({ sub: 'user-1' })).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')}.sig`;
    localStorage.setItem('token', token);
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    await render();

    expect(component.showGettingStarted).toBeTrue();
    component.dismissChecklist();
    expect(component.checklistDismissed).toBeTrue();
    expect(component.showGettingStarted).toBeFalse();
    expect(localStorage.getItem('onboarding.checklistDismissed:user-1')).toBe('true');
  });

  it('navigates to Job Discovery with the selected job when a Top Match is clicked', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    apiServiceSpy.getTopScoredJobs.and.returnValue(Promise.resolve([scoredJob]));
    await render();

    const card = fixture.nativeElement.querySelector('.job-card') as HTMLElement | null;
    expect(card).not.toBeNull();
    expect(card?.textContent).toContain('Senior Backend Engineer');
    card?.click();

    expect(router.navigate).toHaveBeenCalledWith(['/dashboard/job-discovery'], {
      queryParams: { jobId: 'job-1', identityId: 'identity-1' },
    });
  });

  it('shows a Job Profiles empty state CTA when there are no profiles', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([]));
    await render();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Create a Job Profile to see matches');
    const cta = fixture.nativeElement.querySelector('.empty-state-card a') as HTMLAnchorElement | null;
    expect(cta?.getAttribute('href')).toBe('/dashboard/identities');
  });

  it('shows a Job Discovery empty state CTA when profiles exist but no jobs are scored', async () => {
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]));
    await render();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('No matches scored yet');
    const cta = fixture.nativeElement.querySelector('.empty-state-card a') as HTMLAnchorElement | null;
    expect(cta?.getAttribute('href')).toBe('/dashboard/job-discovery');
  });
});
