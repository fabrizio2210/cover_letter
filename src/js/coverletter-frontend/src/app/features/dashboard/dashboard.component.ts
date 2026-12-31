import { Component, OnInit, inject, OnDestroy } from '@angular/core';
import { CommonModule } from '@angular/common';
import { NavigationEnd, Router, RouterModule } from '@angular/router';
import { Subscription } from 'rxjs';
import { filter } from 'rxjs/operators';
import { FeedbackService } from '../../core/services/feedback.service';
import { AuthService } from '../../core/auth/auth.service';
import { OnboardingService } from './onboarding.service';
import { OnboardingOverlayComponent } from './onboarding-overlay.component';

@Component({
  selector: 'app-dashboard',
  standalone: true,
  imports: [CommonModule, RouterModule, OnboardingOverlayComponent],
  templateUrl: './dashboard.component.html',
  styleUrls: ['./dashboard.component.css', '../../styles/feedback.css']
})
export class DashboardComponent implements OnInit, OnDestroy {
  private feedbackService = inject(FeedbackService);
  private authService = inject(AuthService);
  private onboardingService = inject(OnboardingService);
  private router = inject(Router);
  private feedbackSubscription?: Subscription;
  private routeTitleSubscription?: Subscription;
  private expandSidebarSubscription?: Subscription;
  private readonly sidebarCollapsedStorageKey = 'dashboard.sidebarCollapsed';
  private readonly routeTitles: Record<string, string> = {
    '/dashboard': 'Home',
    '/dashboard/job-discovery': 'Job Discovery',
    '/dashboard/identities': 'Job Profiles',
    '/dashboard/settings': 'Settings',
  };

  feedbackMessage = '';
  isError = false;
  isSidebarCollapsed = false;
  pageTitle = 'Home';

  ngOnInit(): void {
    this.restoreSidebarPreference();
    this.updatePageTitle(this.router.url || '/dashboard');

    this.feedbackSubscription = this.feedbackService.feedback$.subscribe(
      ({ message, isError }) => {
        this.feedbackMessage = message;
        this.isError = isError;
        if (message) {
          setTimeout(() => this.feedbackService.clearFeedback(), 5000);
        }
      }
    );

    if (this.router.events?.pipe) {
      this.routeTitleSubscription = this.router.events
        .pipe(filter((event): event is NavigationEnd => event instanceof NavigationEnd))
        .subscribe((event) => this.updatePageTitle(event.urlAfterRedirects || event.url));
    }

    // When the tour points at a sidebar item, make sure the item is visible even
    // if the user had collapsed the sidebar. We do not overwrite their stored preference.
    this.expandSidebarSubscription = this.onboardingService.expandSidebar$.subscribe(() => {
      if (this.isSidebarCollapsed) {
        this.isSidebarCollapsed = false;
      }
    });

    this.onboardingService.openWelcomeIfFirstVisit();
  }

  ngOnDestroy(): void {
    if (this.feedbackSubscription) {
      this.feedbackSubscription.unsubscribe();
    }
    if (this.routeTitleSubscription) {
      this.routeTitleSubscription.unsubscribe();
    }
    if (this.expandSidebarSubscription) {
      this.expandSidebarSubscription.unsubscribe();
    }
  }

  logout(): void {
    this.authService.logout();
  }

  startGuidedTour(): void {
    void this.onboardingService.replayTour();
  }

  toggleSidebar(): void {
    this.isSidebarCollapsed = !this.isSidebarCollapsed;

    try {
      localStorage.setItem(this.sidebarCollapsedStorageKey, String(this.isSidebarCollapsed));
    } catch {
      // Ignore storage errors and keep in-memory preference.
    }
  }

  private updatePageTitle(url: string): void {
    const normalizedPath = (url || '/dashboard')
      .split('?')[0]
      .split('#')[0]
      .replace(/\/+$/, '') || '/dashboard';
    this.pageTitle = this.routeTitles[normalizedPath] || 'Home';
  }

  private restoreSidebarPreference(): void {
    try {
      const storedValue = localStorage.getItem(this.sidebarCollapsedStorageKey);
      if (storedValue === null) {
        this.isSidebarCollapsed = false;
        return;
      }

      this.isSidebarCollapsed = storedValue === 'true';
    } catch {
      this.isSidebarCollapsed = false;
    }
  }
}
