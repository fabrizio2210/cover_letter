import { Component, OnDestroy, OnInit } from '@angular/core';
import { HttpErrorResponse } from '@angular/common/http';
import { Router } from '@angular/router';
import { FormsModule } from '@angular/forms';
import { CommonModule } from '@angular/common';
import { AuthService } from '../../core/auth/auth.service';

export function normalizeLoginEmail(raw: string): string | null {
  const normalized = raw.trim().toLowerCase();
  if (!normalized || normalized.length > 254 || /\s/.test(normalized)) {
    return null;
  }
  const at = normalized.lastIndexOf('@');
  if (at <= 0 || at === normalized.length - 1 || at > 64) {
    return null;
  }
  const local = normalized.slice(0, at);
  const domain = normalized.slice(at + 1);
  if (!local || !domain || local.includes('@') || domain.includes('@')) {
    return null;
  }
  return normalized;
}

@Component({
  selector: 'app-login',
  templateUrl: './login.component.html',
  styleUrls: ['./login.component.css'],
  standalone: true,
  imports: [FormsModule, CommonModule],
})
export class LoginComponent implements OnInit, OnDestroy {
  mode: 'otp' | 'password' = 'otp';
  step: 'email' | 'confirmation' = 'email';
  email = '';
  password = '';
  error = '';
  notice = '';
  submitting = false;
  resending = false;
  resendRemaining = 0;
  expiresInSeconds = 0;
  showCode = false;
  code = '';
  verifying = false;
  passwordLoginEnabled = false;
  private resendTimer: ReturnType<typeof setInterval> | null = null;

  constructor(
    private router: Router,
    private authService: AuthService,
  ) {}

  ngOnInit(): void {
    this.authService.getAuthConfig().subscribe({
      next: (config) => {
        this.passwordLoginEnabled = config.password_login_enabled === true;
      },
      error: () => {
        this.passwordLoginEnabled = false;
      },
    });
  }

  ngOnDestroy(): void {
    this.clearTimer();
  }

  submitEmail(): void {
    if (this.submitting || this.resending) {
      return;
    }
    const email = normalizeLoginEmail(this.email);
    if (!email) {
      this.error = 'Enter a valid email address.';
      return;
    }
    this.email = email;
    this.error = '';
    this.notice = '';
    this.submitting = true;
    this.authService.requestOtp(email).subscribe({
      next: (response) => {
        this.submitting = false;
        this.step = 'confirmation';
        this.showCode = false;
        this.code = '';
        this.expiresInSeconds = response.expires_in_seconds;
        this.startCountdown(response.resend_after_seconds);
      },
      error: (error: HttpErrorResponse) => {
        this.submitting = false;
        this.handleRequestError(error, email);
      },
    });
  }

  resendEmail(): void {
    if (this.resendRemaining > 0 || this.submitting || this.resending) {
      return;
    }
    this.resending = true;
    this.error = '';
    this.notice = '';
    this.authService.requestOtp(this.email).subscribe({
      next: (response) => {
        this.resending = false;
        this.code = '';
        this.notice = 'A new sign-in link and code were sent. Previous ones no longer work.';
        this.expiresInSeconds = response.expires_in_seconds;
        this.startCountdown(response.resend_after_seconds);
      },
      error: (error: HttpErrorResponse) => {
        this.resending = false;
        if (error.status === 429) {
          this.error = this.responseError(error, 'Please wait before requesting another sign-in email');
          this.startCountdown(this.retryAfterSeconds(error));
          return;
        }
        this.error = this.responseError(error, 'Unable to resend the sign-in email. Try again.');
      },
    });
  }

  useDifferentEmail(): void {
    this.clearTimer();
    this.step = 'email';
    this.resendRemaining = 0;
    this.expiresInSeconds = 0;
    this.showCode = false;
    this.code = '';
    this.error = '';
    this.notice = '';
    this.submitting = false;
    this.resending = false;
    this.verifying = false;
  }

  revealCodeInput(): void {
    this.showCode = true;
    this.error = '';
  }

  onCodeInput(event: Event): void {
    const input = event.target as HTMLInputElement;
    this.code = input.value.replace(/\D/g, '').slice(0, 6);
    input.value = this.code;
  }

  get codeValid(): boolean {
    return /^\d{6}$/.test(this.code);
  }

  verifyCode(): void {
    if (!this.codeValid || this.verifying || this.submitting || this.resending) {
      return;
    }
    this.verifying = true;
    this.error = '';
    this.notice = '';
    this.authService.verifyOtpCode(this.email, this.code).subscribe({
      next: (response) => this.completeLogin(response.token),
      error: (error: HttpErrorResponse) => {
        this.verifying = false;
        if (error.status === 429) {
          this.showCode = false;
          this.code = '';
          this.error = this.responseError(error, 'Too many attempts. Request a new sign-in email.');
          return;
        }
        this.code = '';
        this.error = this.responseError(error, 'Invalid or expired sign-in code');
      },
    });
  }

  switchMode(nextMode: 'otp' | 'password'): void {
    this.clearTimer();
    this.mode = nextMode;
    this.error = '';
    this.notice = '';
    this.password = '';
    this.code = '';
    this.showCode = false;
    if (nextMode === 'otp') {
      this.step = 'email';
      this.resendRemaining = 0;
    }
  }

  submitPassword(): void {
    if (this.submitting) {
      return;
    }
    const email = normalizeLoginEmail(this.email);
    if (!email) {
      this.error = 'Enter a valid email address.';
      return;
    }
    this.email = email;
    this.error = '';
    this.submitting = true;
    this.authService.loginWithPassword({ email, password: this.password }).subscribe({
      next: (response) => this.completeLogin(response.token),
      error: (error: HttpErrorResponse) => {
        this.submitting = false;
        if (error.status === 401) {
          this.error = 'Invalid email or password.';
        } else if (error.status === 403) {
          this.error = 'Password login is disabled. Use an email sign-in link instead.';
        } else {
          this.error = this.responseError(error, 'Unable to sign in. Try again.');
        }
      },
    });
  }

  get resendLabel(): string {
    return this.resendRemaining > 0 ? `Resend in ${this.resendRemaining}s` : 'Resend email';
  }

  private handleRequestError(error: HttpErrorResponse, email: string): void {
    if (error.status === 429) {
      this.step = 'confirmation';
      this.email = email;
      this.error = this.responseError(error, 'Please wait before requesting another sign-in email');
      this.startCountdown(this.retryAfterSeconds(error));
      return;
    }
    if (error.status === 400) {
      this.error = this.responseError(error, 'Enter a valid email address.');
    } else if (error.status === 503) {
      this.error = this.responseError(error, 'Authentication is temporarily unavailable. Try again.');
    } else {
      this.error = 'Unable to send a sign-in email. Try again.';
    }
  }

  private retryAfterSeconds(error: HttpErrorResponse): number {
    const value = Number(error.error?.retry_after_seconds);
    return Number.isFinite(value) && value > 0 ? Math.ceil(value) : 60;
  }

  private responseError(error: HttpErrorResponse, fallback: string): string {
    return typeof error.error?.error === 'string' && error.error.error.trim()
      ? error.error.error
      : fallback;
  }

  private startCountdown(seconds: number): void {
    this.clearTimer();
    this.resendRemaining = Number.isFinite(seconds) ? Math.max(0, Math.ceil(seconds)) : 0;
    if (this.resendRemaining === 0) {
      return;
    }
    this.resendTimer = setInterval(() => {
      this.resendRemaining = Math.max(0, this.resendRemaining - 1);
      if (this.resendRemaining === 0) {
        this.clearTimer();
      }
    }, 1000);
  }

  private clearTimer(): void {
    if (this.resendTimer !== null) {
      clearInterval(this.resendTimer);
      this.resendTimer = null;
    }
  }

  private completeLogin(token: string): void {
    this.clearTimer();
    this.authService.setToken(token);
    this.code = '';
    this.password = '';
    void this.router.navigate(['/dashboard']);
  }
}
