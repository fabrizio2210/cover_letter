/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { NavigationEnd, Router, provideRouter } from '@angular/router';
import { BehaviorSubject, Subject } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';
import { FeedbackService } from '../../core/services/feedback.service';
import { DashboardComponent } from './dashboard.component';
import { OnboardingService } from './onboarding.service';

describe('DashboardComponent shell', () => {
  let fixture: ComponentFixture<DashboardComponent>;
  let component: DashboardComponent;
  let routerEvents: Subject<NavigationEnd>;
  let onboardingMock: Record<string, any>;
  let authServiceSpy: jasmine.SpyObj<AuthService>;

  beforeEach(() => {
    localStorage.clear();
    routerEvents = new Subject<NavigationEnd>();
    const routerStub = {
      url: '/dashboard',
      events: routerEvents,
      routerState: { root: {} },
      navigate: jasmine.createSpy('navigate').and.returnValue(Promise.resolve(true)),
      createUrlTree: jasmine.createSpy('createUrlTree').and.returnValue({}),
      serializeUrl: jasmine.createSpy('serializeUrl').and.returnValue('/dashboard'),
      isActive: jasmine.createSpy('isActive').and.returnValue(false),
    };

    const feedbackServiceStub = {
      feedback$: new BehaviorSubject({ message: '', isError: false }),
      clearFeedback: jasmine.createSpy('clearFeedback'),
    };

    authServiceSpy = jasmine.createSpyObj('AuthService', ['logout']);
    onboardingMock = {
      welcomeOpen$: new BehaviorSubject(false),
      tourActive$: new BehaviorSubject(false),
      stepIndex$: new BehaviorSubject(0),
      targetRect$: new BehaviorSubject(null),
      expandSidebar$: new Subject<void>(),
      steps: [],
      currentStepIndex: 0,
      currentStep: null,
      targetRect: null,
      finishButtonLabel: 'Done',
      openWelcomeIfFirstVisit: jasmine.createSpy('openWelcomeIfFirstVisit').and.returnValue(true),
      replayTour: jasmine.createSpy('replayTour').and.returnValue(Promise.resolve()),
    };

    TestBed.configureTestingModule({
      imports: [DashboardComponent],
      providers: [
        provideRouter([]),
        { provide: Router, useValue: routerStub },
        { provide: FeedbackService, useValue: feedbackServiceStub },
        { provide: AuthService, useValue: authServiceSpy },
        { provide: OnboardingService, useValue: onboardingMock },
      ],
    });

    fixture = TestBed.createComponent(DashboardComponent);
    component = fixture.componentInstance;
  });

  it('renders softened shell navigation without placeholder controls and triggers first-login onboarding', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;

    expect(onboardingMock['openWelcomeIfFirstVisit']).toHaveBeenCalled();
    expect(text).toContain('Home');
    expect(text).toContain('Job Discovery');
    expect(text).toContain('Job Profiles');
    expect(text).toContain('Settings');
    expect(text).toContain('Guided Tour');
    expect(text).toContain('Logout');
    expect(text).not.toContain('Dashboard');
    expect(text).not.toContain('Identities');
    expect(fixture.nativeElement.querySelector('.search-box')).toBeNull();
    expect(fixture.nativeElement.querySelector('input[placeholder="Global Search..."]')).toBeNull();
    expect(fixture.nativeElement.querySelector('[title="Notifications"]')).toBeNull();
    expect(fixture.nativeElement.querySelector('[title="History"]')).toBeNull();
  });

  it('derives the top bar title from the active route', () => {
    fixture.detectChanges();
    expect(component.pageTitle).toBe('Home');

    routerEvents.next(new NavigationEnd(1, '/dashboard/identities', '/dashboard/identities'));
    fixture.detectChanges();

    expect(component.pageTitle).toBe('Job Profiles');
    expect((fixture.nativeElement.querySelector('.top-bar-title') as HTMLElement).textContent)
      .toContain('Job Profiles');
  });

  it('replays the guided tour from the shell controls', () => {
    fixture.detectChanges();

    const topBarTour = fixture.nativeElement.querySelector('.top-bar-tour-button') as HTMLButtonElement | null;
    expect(topBarTour).not.toBeNull();
    topBarTour?.click();

    expect(onboardingMock['replayTour']).toHaveBeenCalled();
  });

  it('expands the sidebar for sidebar-targeted tour steps without overwriting storage', () => {
    localStorage.setItem('dashboard.sidebarCollapsed', 'true');
    fixture.detectChanges();
    expect(component.isSidebarCollapsed).toBeTrue();

    onboardingMock['expandSidebar$'].next();

    expect(component.isSidebarCollapsed).toBeFalse();
    expect(localStorage.getItem('dashboard.sidebarCollapsed')).toBe('true');
  });
});
