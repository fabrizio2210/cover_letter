import { Component, OnInit } from '@angular/core';
import { HttpErrorResponse } from '@angular/common/http';
import { ActivatedRoute, Router } from '@angular/router';
import { AuthService } from '../../core/auth/auth.service';

@Component({
  selector: 'app-login-verify',
  standalone: true,
  styleUrls: ['./login.component.css'],
  template: `
    <main class="auth-shell">
      <section class="auth-card" aria-live="polite">
        @if (state === 'loading') {
          <h1>Signing you in...</h1>
          <p class="auth-description">Please wait while we verify your sign-in link.</p>
        } @else if (state === 'invalid') {
          <h1>Sign-in link unavailable</h1>
          <p class="auth-error" role="alert">This sign-in link is invalid or has expired.</p>
          <button class="link-button" type="button" (click)="goToLogin()">Request a new sign-in email</button>
        } @else if (state === 'temporary') {
          <h1>Unable to sign you in</h1>
          <p class="auth-error" role="alert">Sign-in is temporarily unavailable. Please try again shortly.</p>
          <button class="link-button" type="button" (click)="goToLogin()">Back to sign in</button>
        }
      </section>
    </main>
  `,
})
export class LoginVerifyComponent implements OnInit {
  state: 'loading' | 'invalid' | 'temporary' = 'loading';

  constructor(
    private route: ActivatedRoute,
    private router: Router,
    private authService: AuthService,
  ) {}

  goToLogin(): void {
    void this.router.navigate(['/login']);
  }

  ngOnInit(): void {
    const token = this.route.snapshot.queryParamMap.get('token')?.trim() ?? '';
    void this.router.navigate([], {
      relativeTo: this.route,
      replaceUrl: true,
      queryParams: {},
    });

    if (!token) {
      this.state = 'invalid';
      return;
    }

    this.authService.verifyOtpLink(token).subscribe({
      next: (response) => {
        this.authService.setToken(response.token);
        void this.router.navigate(['/dashboard'], { replaceUrl: true });
      },
      error: (error: HttpErrorResponse) => {
        this.state = error.status === 400 ? 'invalid' : 'temporary';
      },
    });
  }
}
