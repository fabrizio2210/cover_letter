/// <reference types="jasmine" />

import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router, convertToParamMap } from '@angular/router';
import { of, throwError } from 'rxjs';

import { ApiService } from '../../core/services/api.service';
import { FeedbackService } from '../../core/services/feedback.service';
import { IdentityContextService } from '../../core/services/identity-context.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import { Identity, JobAlert, UserSettings } from '../../shared/models/models';
import { JobDiscoveryComponent } from './job-discovery.component';

describe('JobDiscoveryComponent job alerts', () => {
  let component: JobDiscoveryComponent;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;
  let identityContextSpy: jasmine.SpyObj<IdentityContextService>;
  let jobAlertsServiceSpy: jasmine.SpyObj<JobAlertsService>;
  let userSettingsServiceSpy: jasmine.SpyObj<UserSettingsService>;
  let routerSpy: jasmine.SpyObj<Router>;

  const identity: Identity = { id: 'identity-1', identity: 'platform-eng' };
  const verifiedSettings: UserSettings = {
    email: 'owner@example.com',
    email_verified: true,
    email_verified_at: null,
  };
  const unverifiedSettings: UserSettings = {
    email: '',
    email_verified: false,
    email_verified_at: null,
  };
  const savedAlert: JobAlert = {
    id: 'alert-1',
    name: 'Go jobs',
    filter: {
      identity_id: 'identity-1',
      company_id: '',
      search: 'go',
      score_threshold: 3,
      min_preferences_met: 0,
      remote_only: true,
      hide_closed: false,
    },
    cadence: 'daily',
    enabled: true,
    tracked_job_count: 2,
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
    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);
    identityContextSpy = jasmine.createSpyObj('IdentityContextService', [
      'getSelectedIdentityId',
      'setSelectedIdentityId',
      'ensureValidIdentityId',
    ]);
    identityContextSpy.getSelectedIdentityId.and.returnValue('');
    identityContextSpy.ensureValidIdentityId.and.callFake((_ids: string[], current: string) => current || 'identity-1');
    jobAlertsServiceSpy = jasmine.createSpyObj('JobAlertsService', [
      'listAlerts',
      'createAlert',
      'updateAlert',
      'deleteAlert',
    ]);
    jobAlertsServiceSpy.listAlerts.and.returnValue(of([]));
    userSettingsServiceSpy = jasmine.createSpyObj('UserSettingsService', ['getSettings']);
    userSettingsServiceSpy.getSettings.and.returnValue(of(verifiedSettings));
    routerSpy = jasmine.createSpyObj('Router', ['navigate']);
    routerSpy.navigate.and.resolveTo(true);

    TestBed.configureTestingModule({
      imports: [JobDiscoveryComponent],
      providers: [
        { provide: ApiService, useValue: apiServiceSpy },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: IdentityContextService, useValue: identityContextSpy },
        { provide: JobAlertsService, useValue: jobAlertsServiceSpy },
        { provide: UserSettingsService, useValue: userSettingsServiceSpy },
        { provide: Router, useValue: routerSpy },
        { provide: ActivatedRoute, useValue: { queryParamMap: of(convertToParamMap({})) } },
      ],
    });

    component = TestBed.createComponent(JobDiscoveryComponent).componentInstance;
    component.identities = [identity];
    component.selectedIdentityId = identity.id;
  });

  it('blocks creating an alert when the user email is not verified', () => {
    userSettingsServiceSpy.getSettings.and.returnValue(of(unverifiedSettings));

    component.openCreateAlertModal();

    expect(userSettingsServiceSpy.getSettings).toHaveBeenCalled();
    expect(component.alertModalOpen).toBeTrue();
    expect(component.alertEmailVerified).toBeFalse();
    expect(component.canSaveAlert).toBeFalse();
  });

  it('creates an alert from the active filter with an auto-suggested name', () => {
    component.selectedCompanyId = 'company-1';
    component.selectedCompanyName = 'Acme';
    component.searchQuery = 'rust';
    component.scoreThreshold = 3.5;
    component.minPreferencesMet = 2;
    component.remoteOnly = true;
    component.hideClosed = true;
    const created: JobAlert = {
      ...savedAlert,
      id: 'alert-new',
      name: 'platform-eng jobs',
      filter: component.activeAlertFilter,
    };
    jobAlertsServiceSpy.createAlert.and.returnValue(of(created));
    jobAlertsServiceSpy.listAlerts.and.returnValue(of([created]));

    component.openCreateAlertModal();
    expect(component.alertFormName).toContain('platform-eng');
    expect(component.alertFormName).toContain('Acme');
    expect(component.alertFormName).toContain('rust');
    expect(component.canSaveAlert).toBeTrue();

    component.alertFormName = 'My Rust Alerts';
    component.alertFormCadence = 'weekly';
    component.saveAlert();

    expect(jobAlertsServiceSpy.createAlert).toHaveBeenCalledWith({
      name: 'My Rust Alerts',
      cadence: 'weekly',
      filter: {
        identity_id: 'identity-1',
        company_id: 'company-1',
        search: 'rust',
        score_threshold: 3.5,
        min_preferences_met: 2,
        remote_only: true,
        hide_closed: true,
      },
    });
    expect(component.alertModalOpen).toBeFalse();
    expect(component.jobAlerts).toEqual([created]);
  });

  it('warns and resets the filter only when replacing filters on edit', () => {
    component.jobAlerts = [savedAlert];
    component.searchQuery = 'rust';
    const updated: JobAlert = { ...savedAlert, filter: { ...savedAlert.filter, search: 'rust' } };
    jobAlertsServiceSpy.updateAlert.and.returnValue(of(updated));
    jobAlertsServiceSpy.listAlerts.and.returnValue(of([updated]));

    component.openEditAlertModal(savedAlert);
    expect(component.alertReplaceFilter).toBeFalse();
    expect(component.alertFilterWouldReplace).toBeFalse();

    component.alertReplaceFilter = true;
    expect(component.alertFilterWouldReplace).toBeTrue();
    component.saveAlert();

    expect(jobAlertsServiceSpy.updateAlert).toHaveBeenCalledWith('alert-1', {
      name: 'Go jobs',
      cadence: 'daily',
      filter: {
        identity_id: 'identity-1',
        company_id: '',
        search: 'rust',
        score_threshold: 0,
        min_preferences_met: 0,
        remote_only: false,
        hide_closed: false,
      },
    });
  });

  it('does not send a filter payload when editing name or cadence without replacement', () => {
    component.jobAlerts = [savedAlert];
    jobAlertsServiceSpy.updateAlert.and.returnValue(of({ ...savedAlert, name: 'Renamed' }));

    component.openEditAlertModal(savedAlert);
    component.alertFormName = 'Renamed';
    component.alertFormCadence = 'weekly';
    component.saveAlert();

    expect(jobAlertsServiceSpy.updateAlert).toHaveBeenCalledWith('alert-1', {
      name: 'Renamed',
      cadence: 'weekly',
    });
  });

  it('applies an alert filter through route query parameters', () => {
    const alert: JobAlert = {
      ...savedAlert,
      filter: {
        identity_id: 'identity-2',
        company_id: 'company-2',
        search: 'go',
        score_threshold: 4,
        min_preferences_met: 2,
        remote_only: true,
        hide_closed: true,
      },
    };
    component.manageAlertsOpen = true;

    component.applyAlertFilter(alert);

    expect(identityContextSpy.setSelectedIdentityId).toHaveBeenCalledWith('identity-2');
    expect(routerSpy.navigate).toHaveBeenCalledWith(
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
    expect(component.manageAlertsOpen).toBeFalse();
  });

  it('shows a verification notice when resume returns 409', () => {
    component.jobAlerts = [{ ...savedAlert, enabled: false }];
    jobAlertsServiceSpy.updateAlert.and.returnValue(
      throwError(() => ({ status: 409, error: { error: 'Verify your email before enabling job alerts' } })),
    );
    userSettingsServiceSpy.getSettings.and.returnValue(of(unverifiedSettings));

    component.toggleAlertEnabled({ ...savedAlert, enabled: false });

    expect(component.alertDrawerNotice).toContain('Verify your email');
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalled();
    expect(userSettingsServiceSpy.getSettings).toHaveBeenCalled();
    expect(component.alertActionId).toBe('');
  });

  it('deletes an alert after confirmation', () => {
    component.jobAlerts = [savedAlert];
    spyOn(window, 'confirm').and.returnValue(true);
    jobAlertsServiceSpy.deleteAlert.and.returnValue(of({ message: 'deleted' }));

    component.deleteAlert(savedAlert);

    expect(jobAlertsServiceSpy.deleteAlert).toHaveBeenCalledWith('alert-1');
    expect(component.jobAlerts).toEqual([]);
  });

  it('does not delete an alert when confirmation is cancelled', () => {
    component.jobAlerts = [savedAlert];
    spyOn(window, 'confirm').and.returnValue(false);

    component.deleteAlert(savedAlert);

    expect(jobAlertsServiceSpy.deleteAlert).not.toHaveBeenCalled();
    expect(component.jobAlerts).toEqual([savedAlert]);
  });
});
