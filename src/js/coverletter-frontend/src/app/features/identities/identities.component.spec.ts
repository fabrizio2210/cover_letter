/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { HttpClientTestingModule, HttpTestingController } from '@angular/common/http/testing';
import { FeedbackService } from '../../core/services/feedback.service';
import { Identity } from '../../shared/models/models';
import { IdentitiesComponent } from './identities.component';

describe('IdentitiesComponent (Job Profiles)', () => {
  let fixture: ComponentFixture<IdentitiesComponent>;
  let component: IdentitiesComponent;
  let httpMock: HttpTestingController;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;

  beforeEach(() => {
    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);
    TestBed.configureTestingModule({
      imports: [IdentitiesComponent, HttpClientTestingModule],
      providers: [{ provide: FeedbackService, useValue: feedbackServiceSpy }],
    });
    httpMock = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(IdentitiesComponent);
    component = fixture.componentInstance;
  });

  afterEach(() => {
    httpMock.verify();
  });

  function loadInitial(identities: Identity[]): void {
    fixture.detectChanges();
    const request = httpMock.expectOne('/api/identities');
    expect(request.request.method).toBe('GET');
    request.flush(identities);
    fixture.detectChanges();
  }

  it('renders softened Job Profiles copy and removes placeholder quick stats', () => {
    loadInitial([
      {
        id: 'identity-1',
        identity: 'backend-engineer',
        name: 'Backend Engineer',
        roles: ['Backend Engineer'],
        preferences: [{ key: 'remote_work', guidance: 'Remote work', weight: 4, enabled: true }],
      },
    ]);

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Job Profiles');
    expect(text).toContain('Backend Engineer');
    expect(text).toContain('Target Roles');
    expect(text).toContain('Automatic job search');
    expect(text).toContain('What Matters to You (AI Scoring Preferences)');
    expect(text).not.toContain('Curated Personas');
    expect(text).not.toContain('Scheduled crawls');
    expect(text).not.toContain('Identity slug');
    expect(fixture.nativeElement.querySelector('.quick-stats')).toBeNull();
    expect(text).not.toContain('Affinity');

    const newProfileButton = fixture.nativeElement.querySelector('[data-tour="new-profile-btn"]') as HTMLElement | null;
    expect(newProfileButton).not.toBeNull();
    expect(newProfileButton?.textContent).toContain('New Profile');
  });

  it('auto-slugifies the profile name and saves quick-add preferences after creating', () => {
    loadInitial([]);
    component.openCreateModal();
    fixture.detectChanges();

    const modalText = fixture.nativeElement.textContent as string;
    expect(modalText).toContain('New Job Profile');
    expect(modalText).toContain('Profile Name');
    expect(modalText).toContain('Quick-add AI preferences');
    expect(modalText).not.toContain('Short bio / focus');

    component.newName = 'Senior Backend Engineer';
    component.newRolesInput = 'backend engineer, golang developer';
    component.toggleQuickAddPreference('remote-work');
    component.toggleQuickAddPreference('tech-stack');
    component.setQuickAddWeight('remote-work', 5);
    fixture.detectChanges();

    component.createIdentity();

    const createRequest = httpMock.expectOne('/api/identities');
    expect(createRequest.request.method).toBe('POST');
    expect(createRequest.request.body).toEqual({
      identity: 'senior-backend-engineer',
      name: 'Senior Backend Engineer',
      roles: ['backend engineer', 'golang developer'],
    });
    createRequest.flush({ id: 'created-1', identity: 'senior-backend-engineer', name: 'Senior Backend Engineer' });

    const prefsRequest = httpMock.expectOne('/api/identities/created-1/preferences');
    expect(prefsRequest.request.method).toBe('PUT');
    const prefs = prefsRequest.request.body.preferences;
    expect(prefs.length).toBe(2);
    expect(prefs[0]).toEqual(jasmine.objectContaining({
      key: 'remote_work',
      guidance: 'Remote or flexible working arrangements',
      weight: 5,
      enabled: true,
    }));
    expect(prefs[1]).toEqual(jasmine.objectContaining({
      key: 'tech_stack',
      guidance: 'Tech stack and tools I enjoy working with',
      weight: 4,
      enabled: true,
    }));
    prefsRequest.flush({ message: 'updated' });

    const reloadRequest = httpMock.expectOne('/api/identities');
    expect(reloadRequest.request.method).toBe('GET');
    reloadRequest.flush([]);

    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Job Profile created.', false);
    expect(component.showCreateModal).toBeFalse();
  });

  it('creates a profile without preferences when none are quick-added', () => {
    loadInitial([]);
    component.openCreateModal();
    component.newName = 'Designer';
    component.createIdentity();

    const createRequest = httpMock.expectOne('/api/identities');
    expect(createRequest.request.body).toEqual({
      identity: 'designer',
      name: 'Designer',
    });
    createRequest.flush({ id: 'created-2', identity: 'designer', name: 'Designer' });

    httpMock.expectNone('/api/identities/created-2/preferences');
    const reloadRequest = httpMock.expectOne('/api/identities');
    reloadRequest.flush([]);
  });

  it('requires a profile name and slugifies accents and punctuation', () => {
    loadInitial([]);
    component.openCreateModal();
    component.newName = '   ';
    component.createIdentity();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Profile name is required.', true);
    httpMock.expectNone('/api/identities');

    component.newName = 'Développeur Full-Stack & API';
    expect(component.slugifyProfileName(component.newName)).toBe('developpeur-full-stack-api');
    expect(component.slugifyProfileName('!!!')).toBe('');
  });

  it('caps preference editing at the default limit of 20', () => {
    loadInitial([]);
    component.editPreferences = Array.from({ length: 20 }, (_, index) => ({
      key: `pref_${index}`,
      guidance: 'Guidance',
      weight: 3,
      enabled: true,
    }));

    component.addPreference();

    expect(component.editPreferences.length).toBe(20);
  });

  it('updates automatic job search through the scheduled-crawl endpoint with softened feedback', () => {
    loadInitial([
      { id: 'identity-1', identity: 'backend', name: 'Backend Engineer', roles: ['Backend Engineer'] },
    ]);

    component.toggleScheduledCrawl(component.identities[0], false);

    const request = httpMock.expectOne('/api/identities/identity-1/scheduled-crawl');
    expect(request.request.method).toBe('PUT');
    expect(request.request.body).toEqual({ scheduled_crawl_enabled: false });
    request.flush({ message: 'ok' });
    expect(component.identities[0].scheduled_crawl_enabled).toBeFalse();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith(
      'Automatic job search disabled for this profile.',
      false,
    );
  });
});
