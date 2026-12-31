import { CommonModule } from '@angular/common';
import { Component, HostListener, OnDestroy, OnInit, inject } from '@angular/core';
import { Subscription } from 'rxjs';
import { OnboardingService, TourStep, TourTargetRect } from './onboarding.service';

@Component({
  selector: 'app-onboarding-overlay',
  standalone: true,
  imports: [CommonModule],
  templateUrl: './onboarding-overlay.component.html',
  styleUrls: ['./onboarding-overlay.component.css'],
})
export class OnboardingOverlayComponent implements OnInit, OnDestroy {
  readonly onboarding = inject(OnboardingService);

  welcomeOpen = false;
  tourActive = false;
  currentStepIndex = 0;
  currentStep: TourStep | null = null;
  targetRect: TourTargetRect | null = null;

  private subscriptions: Subscription[] = [];

  ngOnInit(): void {
    this.subscriptions.push(
      this.onboarding.welcomeOpen$.subscribe((open) => {
        this.welcomeOpen = open;
      }),
      this.onboarding.tourActive$.subscribe((active) => {
        this.tourActive = active;
      }),
      this.onboarding.stepIndex$.subscribe((index) => {
        this.currentStepIndex = index;
        this.currentStep = this.onboarding.steps[index] || null;
      }),
      this.onboarding.targetRect$.subscribe((rect) => {
        this.targetRect = rect;
      }),
    );
    this.currentStepIndex = this.onboarding.currentStepIndex;
    this.currentStep = this.onboarding.currentStep;
    this.targetRect = this.onboarding.targetRect;
  }

  ngOnDestroy(): void {
    this.subscriptions.forEach((subscription) => subscription.unsubscribe());
  }

  get isLastStep(): boolean {
    return this.currentStepIndex >= this.onboarding.steps.length - 1;
  }

  get nextButtonLabel(): string {
    return this.isLastStep ? this.onboarding.finishButtonLabel : 'Next';
  }

  get popoverStyle(): Record<string, string> {
    const viewportWidth = typeof window !== 'undefined' ? window.innerWidth : 1280;
    const viewportHeight = typeof window !== 'undefined' ? window.innerHeight : 800;
    const margin = 12;

    if (viewportWidth <= 640) {
      return {
        top: 'auto',
        right: `${margin}px`,
        bottom: `${margin}px`,
        left: `${margin}px`,
        width: 'auto',
        maxWidth: 'none',
      };
    }

    const rect = this.targetRect;
    if (!rect) {
      return {
        top: '50%',
        left: '50%',
        width: `${Math.min(360, viewportWidth - margin * 2)}px`,
        transform: 'translate(-50%, -50%)',
      };
    }

    const gutter = 16;
    const popoverWidth = Math.min(360, Math.max(260, viewportWidth - gutter * 2));
    const estimatedHeight = 230;
    const gap = 16;

    let left = rect.left;
    let top = rect.top + rect.height + gap;

    if (this.currentStep?.placement === 'right') {
      left = rect.left + rect.width + gap;
      top = rect.top;
    } else if (this.currentStep?.placement === 'left') {
      left = rect.left - popoverWidth - gap;
      top = rect.top;
    } else if (this.currentStep?.placement === 'top') {
      left = rect.left;
      top = rect.top - estimatedHeight - gap;
    }

    if (left + popoverWidth > viewportWidth - gutter) {
      left = viewportWidth - popoverWidth - gutter;
    }
    if (left < gutter) {
      left = gutter;
    }
    if (top + estimatedHeight > viewportHeight - gutter) {
      top = rect.top - estimatedHeight - gap;
    }
    if (top < gutter) {
      top = gutter;
    }

    return {
      top: `${Math.round(top)}px`,
      left: `${Math.round(left)}px`,
      width: `${Math.round(popoverWidth)}px`,
    };
  }

  @HostListener('document:keydown.escape')
  onEscape(): void {
    if (this.welcomeOpen || this.tourActive) {
      this.onboarding.dismiss();
    }
  }

  startQuickTour(): void {
    this.onboarding.startWelcomeTour();
  }

  skipWelcome(): void {
    this.onboarding.skipWelcome();
  }

  closeWelcome(): void {
    this.onboarding.closeWelcome();
  }

  next(): void {
    void this.onboarding.next();
  }

  back(): void {
    void this.onboarding.back();
  }

  skipTour(): void {
    this.onboarding.skipTour();
  }
}
