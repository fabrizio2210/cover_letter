/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { of } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';
import { ApiService } from '../../core/services/api.service';
import { OnboardingOverlayComponent } from './onboarding-overlay.component';
import { OnboardingService } from './onboarding.service';

function addTourAnchor(name: string): HTMLElement {
  const element = document.createElement('button');
  element.setAttribute('data-tour', name);
  element.getBoundingClientRect = () => ({
    top: 100,
    left: 80,
    width: 160,
    height: 44,
    right: 240,
    bottom: 144,
    x: 80,
    y: 100,
    toJSON: () => ({}),
  } as DOMRect);
  document.body.appendChild(element);
  return element;
}

function removeTourAnchors(): void {
  document.querySelectorAll('[data-tour]').forEach((element) => element.remove());
}

describe('OnboardingService', () => {
  let service: OnboardingService;
  let routerSpy: jasmine.SpyObj<Router>;
  let authServiceSpy: jasmine.SpyObj<AuthService>;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;

  beforeEach(() => {
    localStorage.clear();
    removeTourAnchors();
    routerSpy = jasmine.createSpyObj('Router', ['navigate']);
    routerSpy.navigate.and.returnValue(Promise.resolve(true));
    authServiceSpy = jasmine.createSpyObj('AuthService', ['getSubject']);
    authServiceSpy.getSubject.and.returnValue('user-1');
    apiServiceSpy = jasmine.createSpyObj('ApiService', ['getIdentities']);
    apiServiceSpy.getIdentities.and.returnValue(of([]));

    TestBed.configureTestingModule({
      providers: [
        OnboardingService,
        { provide: Router, useValue: routerSpy },
        { provide: AuthService, useValue: authServiceSpy },
        { provide: ApiService, useValue: apiServiceSpy },
      ],
    });

    service = TestBed.inject(OnboardingService);
  });

  afterEach(() => {
    localStorage.clear();
    removeTourAnchors();
  });

  it('opens the welcome modal on first visit and persists tourSeen per user', () => {
    expect(service.hasSeenTour()).toBeFalse();
    expect(service.openWelcomeIfFirstVisit()).toBeTrue();
    expect(service.welcomeOpen).toBeTrue();

    service.skipWelcome();

    expect(service.welcomeOpen).toBeFalse();
    expect(service.hasSeenTour()).toBeTrue();
    expect(localStorage.getItem('onboarding.tourSeen:user-1')).toBe('true');
    expect(service.openWelcomeIfFirstVisit()).toBeFalse();

    // A different authenticated user sharing the browser still sees onboarding.
    authServiceSpy.getSubject.and.returnValue('user-2');
    expect(service.hasSeenTour()).toBeFalse();
    expect(service.openWelcomeIfFirstVisit()).toBeTrue();
    service.skipWelcome();
    expect(localStorage.getItem('onboarding.tourSeen:user-2')).toBe('true');
  });

  it('falls back to the default storage scope when no JWT subject is available', () => {
    authServiceSpy.getSubject.and.returnValue(null);
    service.openWelcomeIfFirstVisit();
    service.skipWelcome();
    expect(localStorage.getItem('onboarding.tourSeen:default')).toBe('true');
  });

  it('walks through the four cross-route steps and can be replayed', async () => {
    addTourAnchor('nav-job-profiles');
    addTourAnchor('new-profile-btn');
    addTourAnchor('nav-job-discovery');
    addTourAnchor('find-jobs-btn');

    await service.startTour();

    expect(service.tourActive).toBeTrue();
    expect(service.steps.length).toBe(4);
    expect(service.currentStepIndex).toBe(0);
    expect(service.currentStep?.targetSelector).toBe('[data-tour="nav-job-profiles"]');
    expect(service.targetRect).not.toBeNull();
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard']);

    await service.next();
    expect(service.currentStepIndex).toBe(1);
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard/identities']);
    expect(service.targetRect).not.toBeNull();

    await service.next();
    expect(service.currentStepIndex).toBe(2);
    expect(service.currentStep?.targetSelector).toBe('[data-tour="nav-job-discovery"]');

    await service.next();
    expect(service.currentStepIndex).toBe(3);
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard/job-discovery']);
    expect(service.targetRect).not.toBeNull();

    service.skipTour();
    expect(service.tourActive).toBeFalse();

    routerSpy.navigate.calls.reset();
    await service.replayTour();
    expect(service.tourActive).toBeTrue();
    expect(service.currentStepIndex).toBe(0);
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard']);
  });

  it('expands the sidebar when a sidebar step activates', async () => {
    addTourAnchor('nav-job-profiles');
    let expanded = false;
    const subscription = service.expandSidebar$.subscribe(() => {
      expanded = true;
    });

    await service.startTour();
    expect(expanded).toBeTrue();
    subscription.unsubscribe();
  });

  it('smart finish navigates to Job Profiles when the user has zero profiles', async () => {
    addTourAnchor('nav-job-profiles');
    addTourAnchor('new-profile-btn');
    addTourAnchor('nav-job-discovery');
    addTourAnchor('find-jobs-btn');
    apiServiceSpy.getIdentities.and.returnValue(of([]));

    await service.startTour();
    await service.next();
    await service.next();
    await service.next();

    expect(service.currentStepIndex).toBe(3);
    expect(service.finishButtonLabel).toBe('Create My First Profile');

    routerSpy.navigate.calls.reset();
    await service.finish();

    expect(service.tourActive).toBeFalse();
    expect(service.hasSeenTour()).toBeTrue();
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard/identities']);
  });

  it('smart finish stays on Job Discovery when profiles exist', async () => {
    addTourAnchor('nav-job-profiles');
    addTourAnchor('new-profile-btn');
    addTourAnchor('nav-job-discovery');
    addTourAnchor('find-jobs-btn');
    apiServiceSpy.getIdentities.and.returnValue(of([
      { id: 'identity-1', identity: 'backend-engineer', name: 'Backend Engineer' },
    ]));

    await service.startTour();
    await service.refreshProfileCount();
    expect(service.finishButtonLabel).toBe('Done');

    routerSpy.navigate.calls.reset();
    await service.finish();

    expect(service.tourActive).toBeFalse();
    expect(service.hasSeenTour()).toBeTrue();
    expect(routerSpy.navigate).not.toHaveBeenCalled();
  });

  it('tracks checklist dismissal per user', () => {
    expect(service.isChecklistDismissed()).toBeFalse();
    service.dismissChecklist();
    expect(service.isChecklistDismissed()).toBeTrue();
    expect(localStorage.getItem('onboarding.checklistDismissed:user-1')).toBe('true');

    authServiceSpy.getSubject.and.returnValue('user-2');
    expect(service.isChecklistDismissed()).toBeFalse();
  });
});

describe('OnboardingOverlayComponent', () => {
  let fixture: ComponentFixture<OnboardingOverlayComponent>;
  let component: OnboardingOverlayComponent;
  let service: OnboardingService;
  let routerSpy: jasmine.SpyObj<Router>;
  let authServiceSpy: jasmine.SpyObj<AuthService>;
  let apiServiceSpy: jasmine.SpyObj<ApiService>;

  beforeEach(() => {
    localStorage.clear();
    removeTourAnchors();
    routerSpy = jasmine.createSpyObj('Router', ['navigate']);
    routerSpy.navigate.and.returnValue(Promise.resolve(true));
    authServiceSpy = jasmine.createSpyObj('AuthService', ['getSubject']);
    authServiceSpy.getSubject.and.returnValue('user-1');
    apiServiceSpy = jasmine.createSpyObj('ApiService', ['getIdentities']);
    apiServiceSpy.getIdentities.and.returnValue(of([]));

    TestBed.configureTestingModule({
      imports: [OnboardingOverlayComponent],
      providers: [
        OnboardingService,
        { provide: Router, useValue: routerSpy },
        { provide: AuthService, useValue: authServiceSpy },
        { provide: ApiService, useValue: apiServiceSpy },
      ],
    });

    service = TestBed.inject(OnboardingService);
    fixture = TestBed.createComponent(OnboardingOverlayComponent);
    component = fixture.componentInstance;
  });

  afterEach(() => {
    localStorage.clear();
    removeTourAnchors();
  });

  it('renders the welcome modal and skip action', () => {
    service.openWelcomeIfFirstVisit();
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('Welcome to The Curator');
    expect(text).toContain('Start Quick Tour');
    expect(text).toContain('Skip for now');

    component.skipWelcome();
    fixture.detectChanges();
    expect(service.welcomeOpen).toBeFalse();
    expect(service.hasSeenTour()).toBeTrue();
  });

  it('renders the spotlight tour with step counter and controls', async () => {
    addTourAnchor('nav-job-profiles');
    addTourAnchor('new-profile-btn');
    addTourAnchor('nav-job-discovery');
    addTourAnchor('find-jobs-btn');

    await service.startTour();
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('1 of 4');
    expect(text).toContain('Start here to tell us which job titles you want');
    expect(text).toContain('Next');
    expect(text).toContain('Skip');
    expect(fixture.nativeElement.querySelector('.tour-highlight')).not.toBeNull();
    expect(fixture.nativeElement.querySelector('.tour-popover')).not.toBeNull();
  });

  it('dismisses the welcome modal or tour on Escape', () => {
    service.openWelcomeIfFirstVisit();
    fixture.detectChanges();
    component.onEscape();
    expect(service.welcomeOpen).toBeFalse();
    expect(service.hasSeenTour()).toBeTrue();
  });
});
