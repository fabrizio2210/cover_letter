/// <reference types="jasmine" />

import { SimpleChange } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router } from '@angular/router';
import { of, throwError } from 'rxjs';

import { FeedbackService } from '../../core/services/feedback.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import { Identity, JobAlert, JobAlertFilter, UserSettings } from '../../shared/models/models';
import { JobDiscoveryAlertsComponent } from './job-discovery-alerts.component';

describe('JobDiscoveryAlertsComponent', () => {
  let fixture: ComponentFixture<JobDiscoveryAlertsComponent>;
  let component: JobDiscoveryAlertsComponent;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;
  let jobAlertsServiceSpy: jasmine.SpyObj<JobAlertsService>;
  let userSettingsServiceSpy: jasmine.SpyObj<UserSettingsService>;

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

  function setTokenSubject(sub: string): void {
    const payload = btoa(JSON.stringify({ sub }));
    localStorage.setItem('token', `header.${payload}.signature`);
  }

  function triggerIdentitiesChange(identities: Identity[]): void {
    const previous = component.identities;
    component.identities = identities;
    component.ngOnChanges({ identities: new SimpleChange(previous, identities, false) });
  }

  beforeEach(() => {
    localStorage.clear();
    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);
    jobAlertsServiceSpy = jasmine.createSpyObj('JobAlertsService', [
      'listAlerts',
      'createAlert',
      'updateAlert',
      'deleteAlert',
    ]);
    jobAlertsServiceSpy.listAlerts.and.returnValue(of([]));
    userSettingsServiceSpy = jasmine.createSpyObj('UserSettingsService', ['getSettings']);
    userSettingsServiceSpy.getSettings.and.returnValue(of(verifiedSettings));
    const routerSpy = jasmine.createSpyObj('Router', ['navigate', 'createUrlTree', 'serializeUrl']);
    routerSpy.createUrlTree.and.returnValue({} as any);
    routerSpy.serializeUrl.and.returnValue('/dashboard/settings');
    (routerSpy as any).events = of();

    TestBed.configureTestingModule({
      imports: [JobDiscoveryAlertsComponent],
      providers: [
        { provide: FeedbackService, useValue: feedbackServiceSpy },
        { provide: JobAlertsService, useValue: jobAlertsServiceSpy },
        { provide: UserSettingsService, useValue: userSettingsServiceSpy },
        { provide: Router, useValue: routerSpy },
        { provide: ActivatedRoute, useValue: {} },
      ],
    });

    fixture = TestBed.createComponent(JobDiscoveryAlertsComponent);
    component = fixture.componentInstance;
    component.identities = [identity];
    component.activeFilter = {
      identity_id: identity.id,
      company_id: '',
      search: '',
      score_threshold: 0,
      min_preferences_met: 0,
      remote_only: false,
      hide_closed: false,
    };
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
    component.activeFilter = {
      identity_id: identity.id,
      company_id: 'company-1',
      search: 'rust',
      score_threshold: 3.5,
      min_preferences_met: 2,
      remote_only: true,
      hide_closed: true,
    };
    const created: JobAlert = {
      ...savedAlert,
      id: 'alert-new',
      name: 'platform-eng jobs',
      filter: component.activeFilter,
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
    component.activeFilter = {
      identity_id: identity.id,
      company_id: '',
      search: 'rust',
      score_threshold: 0,
      min_preferences_met: 0,
      remote_only: false,
      hide_closed: false,
    };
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

  it('emits a normalized alert filter and closes the drawer', () => {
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
    let emitted: JobAlertFilter | null = null;
    component.filterApplied.subscribe((filter) => (emitted = filter));
    component.manageAlertsOpen = true;

    component.applyAlertFilter(alert);

    expect(emitted!).toEqual(alert.filter);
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

  it('shows the email alerts hint once per user and persists dismissal', () => {
    setTokenSubject('user-a');

    triggerIdentitiesChange([identity]);

    expect(component.showAlertsHint).toBeTrue();
    expect(userSettingsServiceSpy.getSettings).toHaveBeenCalled();

    component.dismissAlertsHint();
    expect(component.showAlertsHint).toBeFalse();

    triggerIdentitiesChange([identity]);
    expect(component.showAlertsHint).toBeFalse();

    component.alertsHintVisible = false;
    setTokenSubject('user-b');
    triggerIdentitiesChange([identity]);
    expect(component.showAlertsHint).toBeTrue();
  });

  it('does not show the alerts hint without a Job Profile', () => {
    setTokenSubject('user-a');

    triggerIdentitiesChange([]);

    expect(component.showAlertsHint).toBeFalse();
    expect(userSettingsServiceSpy.getSettings).not.toHaveBeenCalled();
  });

  it('renders a Settings link in the hint when email is not verified', () => {
    setTokenSubject('user-a');
    userSettingsServiceSpy.getSettings.and.returnValue(of(unverifiedSettings));

    triggerIdentitiesChange([identity]);
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent;
    expect(component.showAlertsHint).toBeTrue();
    expect(text).toContain('Get new matches by email');
    expect(text).toContain('Verify your email in Settings');
    expect(component.alertEmailVerified).toBeFalse();
  });

  it('opens the alert modal from the hint and dismisses the hint', () => {
    setTokenSubject('user-a');
    triggerIdentitiesChange([identity]);

    component.createAlertFromHint();

    expect(component.showAlertsHint).toBeFalse();
    expect(component.alertModalOpen).toBeTrue();
    expect(component.alertEditingId).toBeNull();
    expect(localStorage.getItem('onboarding.alertsHintSeen:user-a')).toBe('true');
  });
});
