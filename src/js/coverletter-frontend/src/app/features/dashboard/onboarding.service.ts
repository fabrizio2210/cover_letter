import { Injectable, inject } from '@angular/core';
import { Router } from '@angular/router';
import { BehaviorSubject, Observable, Subject, firstValueFrom } from 'rxjs';
import { AuthService } from '../../core/auth/auth.service';
import { ApiService } from '../../core/services/api.service';

export interface TourStep {
  id: string;
  title: string;
  body: string;
  route?: string;
  targetSelector: string;
  placement: 'right' | 'bottom' | 'left' | 'top';
}

export interface TourTargetRect {
  top: number;
  left: number;
  width: number;
  height: number;
}

const TOUR_STEPS: TourStep[] = [
  {
    id: 'profiles-nav',
    title: 'Job Profiles',
    body: 'Start here to tell us which job titles you want and what matters most to you (like remote work, tech stack, or company stage).',
    route: '/dashboard',
    targetSelector: '[data-tour="nav-job-profiles"]',
    placement: 'right',
  },
  {
    id: 'new-profile',
    title: 'Create a Job Profile',
    body: 'Create a profile with your target roles (what we search for) and preferences with weights (how the AI scores every match from 0 to 5).',
    route: '/dashboard/identities',
    targetSelector: '[data-tour="new-profile-btn"]',
    placement: 'bottom',
  },
  {
    id: 'discovery-nav',
    title: 'Job Discovery',
    body: 'Once your profile is saved, head here to launch searches, filter by AI score, and set up email alerts.',
    targetSelector: '[data-tour="nav-job-discovery"]',
    placement: 'right',
  },
  {
    id: 'find-jobs',
    title: 'Find Jobs',
    body: "Pick your profile on the left and click Find Jobs. Searching and AI scoring run in the background—results appear automatically as they're ready.",
    route: '/dashboard/job-discovery',
    targetSelector: '[data-tour="find-jobs-btn"]',
    placement: 'bottom',
  },
];

@Injectable({ providedIn: 'root' })
export class OnboardingService {
  private readonly router = inject(Router);
  private readonly authService = inject(AuthService);
  private readonly apiService = inject(ApiService);

  readonly steps: TourStep[] = TOUR_STEPS;

  private readonly welcomeOpenSubject = new BehaviorSubject<boolean>(false);
  private readonly tourActiveSubject = new BehaviorSubject<boolean>(false);
  private readonly stepIndexSubject = new BehaviorSubject<number>(0);
  private readonly targetRectSubject = new BehaviorSubject<TourTargetRect | null>(null);
  private readonly profileCountSubject = new BehaviorSubject<number>(0);

  readonly welcomeOpen$: Observable<boolean> = this.welcomeOpenSubject.asObservable();
  readonly tourActive$: Observable<boolean> = this.tourActiveSubject.asObservable();
  readonly stepIndex$: Observable<number> = this.stepIndexSubject.asObservable();
  readonly targetRect$: Observable<TourTargetRect | null> = this.targetRectSubject.asObservable();
  readonly profileCount$: Observable<number> = this.profileCountSubject.asObservable();

  /** Emits when a sidebar-targeted tour step needs the collapsed sidebar expanded. */
  readonly expandSidebar$ = new Subject<void>();

  private activationCounter = 0;
  private trackedTarget: Element | null = null;
  private trackingFrame: number | null = null;
  private trackingTimeout: ReturnType<typeof setTimeout> | null = null;

  get welcomeOpen(): boolean {
    return this.welcomeOpenSubject.value;
  }

  get tourActive(): boolean {
    return this.tourActiveSubject.value;
  }

  get currentStepIndex(): number {
    return this.stepIndexSubject.value;
  }

  get currentStep(): TourStep | null {
    return this.steps[this.currentStepIndex] || null;
  }

  get targetRect(): TourTargetRect | null {
    return this.targetRectSubject.value;
  }

  get profileCount(): number {
    return this.profileCountSubject.value;
  }

  get finishButtonLabel(): string {
    return this.profileCount === 0 ? 'Create My First Profile' : 'Done';
  }

  private tourSeenStorageKey(): string {
    return `onboarding.tourSeen:${this.userScope()}`;
  }

  private checklistDismissedStorageKey(): string {
    return `onboarding.checklistDismissed:${this.userScope()}`;
  }

  private userScope(): string {
    return this.authService.getSubject?.() || 'default';
  }

  hasSeenTour(): boolean {
    try {
      return localStorage.getItem(this.tourSeenStorageKey()) === 'true';
    } catch {
      return false;
    }
  }

  markTourSeen(): void {
    try {
      localStorage.setItem(this.tourSeenStorageKey(), 'true');
    } catch {
      // Ignore storage errors and continue in-memory.
    }
  }

  isChecklistDismissed(): boolean {
    try {
      return localStorage.getItem(this.checklistDismissedStorageKey()) === 'true';
    } catch {
      return false;
    }
  }

  dismissChecklist(): void {
    try {
      localStorage.setItem(this.checklistDismissedStorageKey(), 'true');
    } catch {
      // Ignore storage errors and continue in-memory.
    }
  }

  /** Opens the Welcome Modal only for users who have not seen onboarding yet. */
  openWelcomeIfFirstVisit(): boolean {
    if (this.hasSeenTour()) {
      return false;
    }
    this.welcomeOpenSubject.next(true);
    return true;
  }

  startWelcomeTour(): void {
    this.welcomeOpenSubject.next(false);
    this.markTourSeen();
    void this.startTour();
  }

  skipWelcome(): void {
    this.welcomeOpenSubject.next(false);
    this.markTourSeen();
  }

  closeWelcome(): void {
    this.skipWelcome();
  }

  replayTour(): Promise<void> {
    return this.startTour();
  }

  async startTour(): Promise<void> {
    this.markTourSeen();
    this.welcomeOpenSubject.next(false);
    this.tourActiveSubject.next(true);
    this.stepIndexSubject.next(0);
    this.stopTracking();
    this.targetRectSubject.next(null);
    const profileRefresh = this.refreshProfileCount();
    await this.activateStep(0);
    await profileRefresh;
  }

  async next(): Promise<void> {
    if (!this.tourActiveSubject.value) {
      return;
    }
    const nextIndex = this.currentStepIndex + 1;
    if (nextIndex >= this.steps.length) {
      await this.finish();
      return;
    }
    await this.activateStep(nextIndex);
  }

  async back(): Promise<void> {
    if (!this.tourActiveSubject.value || this.currentStepIndex <= 0) {
      return;
    }
    await this.activateStep(this.currentStepIndex - 1);
  }

  skipTour(): void {
    this.stopTour();
    this.markTourSeen();
  }

  dismiss(): void {
    if (this.welcomeOpenSubject.value) {
      this.skipWelcome();
      return;
    }
    if (this.tourActiveSubject.value) {
      this.skipTour();
    }
  }

  async finish(): Promise<void> {
    await this.refreshProfileCount();
    const needsFirstProfile = this.profileCount === 0;
    this.stopTour();
    this.markTourSeen();
    if (needsFirstProfile) {
      await this.navigateTo('/dashboard/identities');
    }
  }

  async refreshProfileCount(): Promise<number> {
    try {
      const getIdentities = this.apiService.getIdentities;
      if (typeof getIdentities !== 'function') {
        this.profileCountSubject.next(0);
        return 0;
      }
      const identities = await firstValueFrom(getIdentities.call(this.apiService));
      this.profileCountSubject.next(Array.isArray(identities) ? identities.length : 0);
    } catch {
      this.profileCountSubject.next(0);
    }
    return this.profileCountSubject.value;
  }

  private async activateStep(index: number): Promise<void> {
    const activation = ++this.activationCounter;
    const step = this.steps[index];
    if (!step) {
      return;
    }

    this.stopTracking();
    this.stepIndexSubject.next(index);
    this.targetRectSubject.next(null);

    if (step.targetSelector.includes('data-tour="nav-')) {
      this.expandSidebar$.next();
    }

    if (index === this.steps.length - 1) {
      await this.refreshProfileCount();
      if (activation !== this.activationCounter || !this.tourActiveSubject.value) {
        return;
      }
    }

    if (step.route) {
      await this.navigateTo(step.route);
      if (activation !== this.activationCounter || !this.tourActiveSubject.value) {
        return;
      }
    }

    const target = await this.waitForElement(
      step.targetSelector,
      () => activation !== this.activationCounter || !this.tourActiveSubject.value,
    );
    if (activation !== this.activationCounter || !this.tourActiveSubject.value) {
      return;
    }

    if (target) {
      this.trackTarget(target);
    }
  }

  private async navigateTo(path: string): Promise<void> {
    try {
      const navigation = this.router.navigate([path]);
      if (navigation && typeof (navigation as Promise<boolean>).then === 'function') {
        await navigation;
      }
    } catch {
      // Navigation failures should not break the tour.
    }
  }

  private waitForElement(selector: string, isCancelled: () => boolean): Promise<Element | null> {
    const immediate = this.queryTarget(selector);
    if (immediate) {
      return Promise.resolve(immediate);
    }

    const timeoutMs = 1500;
    const startedAt = Date.now();

    return new Promise((resolve) => {
      const poll = (): void => {
        if (isCancelled()) {
          resolve(null);
          return;
        }
        const element = this.queryTarget(selector);
        if (element) {
          resolve(element);
          return;
        }
        if (Date.now() - startedAt >= timeoutMs) {
          resolve(null);
          return;
        }
        setTimeout(poll, 50);
      };
      setTimeout(poll, 50);
    });
  }

  private queryTarget(selector: string): Element | null {
    if (typeof document === 'undefined') {
      return null;
    }
    return document.querySelector(selector);
  }

  private trackTarget(element: Element): void {
    this.stopTracking();
    this.trackedTarget = element;
    this.updateTargetRect(element);

    const tick = (): void => {
      if (
        !this.tourActiveSubject.value ||
        this.trackedTarget !== element ||
        !element.isConnected
      ) {
        this.stopTracking();
        return;
      }

      this.updateTargetRect(element);
      if (typeof requestAnimationFrame === 'function') {
        this.trackingFrame = requestAnimationFrame(tick);
      } else {
        this.trackingTimeout = setTimeout(tick, 100);
      }
    };

    if (typeof requestAnimationFrame === 'function') {
      this.trackingFrame = requestAnimationFrame(tick);
    } else {
      this.trackingTimeout = setTimeout(tick, 100);
    }
  }

  private updateTargetRect(element: Element): void {
    if (typeof window === 'undefined') {
      return;
    }

    let rect = element.getBoundingClientRect();
    const shouldScroll = this.shouldBringIntoView(rect);

    if (shouldScroll && (rect.width > 0 || rect.height > 0)) {
      try {
        element.scrollIntoView?.({ block: 'center', inline: 'nearest' });
        rect = element.getBoundingClientRect();
      } catch {
        // Ignore unsupported scroll options in tests/older browsers.
      }
    }

    const next: TourTargetRect = {
      top: rect.top,
      left: rect.left,
      width: rect.width,
      height: rect.height,
    };
    const previous = this.targetRectSubject.value;
    if (
      !previous ||
      Math.abs(previous.top - next.top) > 0.5 ||
      Math.abs(previous.left - next.left) > 0.5 ||
      Math.abs(previous.width - next.width) > 0.5 ||
      Math.abs(previous.height - next.height) > 0.5
    ) {
      this.targetRectSubject.next(next);
    }
  }

  private shouldBringIntoView(rect: DOMRect): boolean {
    if (typeof window === 'undefined' || rect.width <= 0 || rect.height <= 0) {
      return false;
    }

    const safeTop = 12;
    const safeBottomMargin = window.innerWidth <= 640 ? 300 : 24;
    return (
      rect.top < safeTop ||
      rect.left < 0 ||
      rect.right > window.innerWidth ||
      rect.bottom > window.innerHeight - safeBottomMargin
    );
  }

  private stopTracking(): void {
    if (this.trackingFrame !== null) {
      if (typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(this.trackingFrame);
      }
      this.trackingFrame = null;
    }
    if (this.trackingTimeout !== null) {
      clearTimeout(this.trackingTimeout);
      this.trackingTimeout = null;
    }
    this.trackedTarget = null;
  }

  private stopTour(): void {
    this.activationCounter += 1;
    this.stopTracking();
    this.tourActiveSubject.next(false);
    this.welcomeOpenSubject.next(false);
    this.targetRectSubject.next(null);
  }
}
