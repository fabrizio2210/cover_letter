import { Component, OnDestroy, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { FormsModule } from '@angular/forms';
import { FeedbackService } from '../../core/services/feedback.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import {
  EmailVerificationCodeResponse,
  UserSettings,
} from '../../shared/models/models';

@Component({
  selector: 'app-settings',
  standalone: true,
  imports: [CommonModule, FormsModule],
  templateUrl: './settings.component.html',
  styleUrls: ['./settings.component.css']
})
export class SettingsComponent implements OnInit, OnDestroy {
  private readonly userSettingsService = inject(UserSettingsService);
  private readonly feedbackService = inject(FeedbackService);
  private countdownId: ReturnType<typeof setInterval> | null = null;

  settings: UserSettings | null = null;
  email = '';
  savedEmail = '';

  loading = true;
  loadFailed = false;
  saving = false;
  removing = false;
  fieldError = '';

  sendingCode = false;
  verifyingCode = false;
  codeRequested = false;
  verificationCode = '';
  resendSeconds = 0;
  verificationNotice = '';
  verificationError = '';

  ngOnInit(): void {
    this.loadSettings();
  }

  ngOnDestroy(): void {
    this.stopCountdown();
  }

  get normalizedEmail(): string {
    return this.email.trim().toLowerCase();
  }

  get normalizedCode(): string {
    return this.verificationCode.replace(/\D/g, '');
  }

  get hasStoredEmail(): boolean {
    return this.savedEmail.length > 0;
  }

  get isVerified(): boolean {
    return Boolean(this.settings?.email_verified);
  }

  get hasUnsavedEmailChanges(): boolean {
    return this.emailChanged;
  }

  get canSave(): boolean {
    return !this.loading
      && !this.loadFailed
      && !this.isBusy
      && this.emailChanged
      && this.isValidEmail(this.normalizedEmail);
  }

  get canSendCode(): boolean {
    return !this.loading
      && !this.loadFailed
      && this.hasStoredEmail
      && !this.isVerified
      && !this.isBusy
      && !this.emailChanged
      && !this.codeRequested
      && this.resendSeconds <= 0;
  }

  get canResendCode(): boolean {
    return this.codeRequested
      && this.resendSeconds <= 0
      && !this.isBusy
      && !this.emailChanged
      && !this.isVerified;
  }

  get canVerifyCode(): boolean {
    return this.codeRequested
      && !this.isBusy
      && !this.emailChanged
      && this.normalizedCode.length === 6;
  }

  get isBusy(): boolean {
    return this.saving || this.removing || this.sendingCode || this.verifyingCode;
  }

  get emailChanged(): boolean {
    return this.normalizedEmail !== this.savedEmail;
  }

  loadSettings(): void {
    this.loading = true;
    this.loadFailed = false;
    this.fieldError = '';
    this.sendingCode = false;
    this.verifyingCode = false;
    this.resetVerificationFlow();

    this.userSettingsService.getSettings().subscribe({
      next: (settings) => {
        this.loading = false;
        this.loadFailed = false;
        this.applySettings(settings);
      },
      error: () => {
        this.loading = false;
        this.loadFailed = true;
        this.settings = null;
        this.email = '';
        this.savedEmail = '';
      }
    });
  }

  onEmailChange(): void {
    this.fieldError = '';
  }

  onCodeChange(): void {
    const digits = this.normalizedCode.slice(0, 6);
    if (this.verificationCode !== digits) {
      this.verificationCode = digits;
    }
    this.verificationError = '';
  }

  save(): void {
    if (!this.canSave) {
      return;
    }

    const email = this.normalizedEmail;
    this.saving = true;
    this.fieldError = '';

    this.userSettingsService.updateEmail(email).subscribe({
      next: (settings) => {
        this.saving = false;
        this.resetVerificationFlow();
        this.applySettings(settings);
        this.feedbackService.showFeedback('Email saved.');
      },
      error: (error: unknown) => {
        this.saving = false;
        const message = this.errorMessage(error, 'Failed to save email.');
        this.fieldError = message;
        this.feedbackService.showFeedback(message, true);
      }
    });
  }

  remove(): void {
    if (!this.hasStoredEmail || this.isBusy) {
      return;
    }

    this.removing = true;
    this.fieldError = '';

    this.userSettingsService.removeEmail().subscribe({
      next: (settings) => {
        this.removing = false;
        this.resetVerificationFlow();
        this.applySettings(settings);
        this.feedbackService.showFeedback('Email removed.');
      },
      error: (error: unknown) => {
        this.removing = false;
        const message = this.errorMessage(error, 'Failed to remove email.');
        this.fieldError = message;
        this.feedbackService.showFeedback(message, true);
      }
    });
  }

  sendCode(): void {
    if (!this.canSendCode) {
      return;
    }
    this.requestVerificationCode(false);
  }

  resendCode(): void {
    if (!this.canResendCode) {
      return;
    }
    this.requestVerificationCode(true);
  }

  verifyCode(): void {
    if (!this.canVerifyCode) {
      return;
    }

    this.verifyingCode = true;
    this.verificationError = '';

    this.userSettingsService.verifyEmail(this.normalizedCode).subscribe({
      next: (settings) => {
        this.verifyingCode = false;
        this.resetVerificationFlow();
        this.applySettings(settings);
        this.feedbackService.showFeedback('Email verified.');
      },
      error: (error: unknown) => {
        this.verifyingCode = false;
        const message = this.errorMessage(error, 'Failed to verify email.');
        const status = this.httpStatus(error);

        if (status === 409) {
          this.feedbackService.showFeedback(message, true);
          this.loadSettings();
          return;
        }

        if (status === 429) {
          this.stopCountdown();
          this.codeRequested = false;
          this.verificationCode = '';
          this.resendSeconds = 0;
          this.verificationNotice = '';
        } else if (status === 400) {
          this.verificationCode = '';
        }

        this.verificationError = message;
        this.feedbackService.showFeedback(message, true);
      }
    });
  }

  private requestVerificationCode(isResend: boolean): void {
    this.sendingCode = true;
    this.verificationError = '';

    this.userSettingsService.sendEmailVerificationCode().subscribe({
      next: (response) => {
        this.sendingCode = false;
        this.enterCodeEntry(
          this.positiveSeconds(response?.resend_after_seconds),
          isResend
            ? `A new code was sent to ${this.savedEmail}.`
            : `We sent a 6-digit code to ${this.savedEmail}.`
        );
      },
      error: (error: unknown) => {
        this.sendingCode = false;
        const status = this.httpStatus(error);

        if (status === 409) {
          const message = this.errorMessage(error, 'Email settings changed. Refreshing…');
          this.feedbackService.showFeedback(message, true);
          this.loadSettings();
          return;
        }

        if (status === 429) {
          const body = this.errorBody(error);
          const retryAfter = this.positiveSeconds(body?.['retry_after_seconds']);
          if (body?.['verification_pending'] === true) {
            this.codeRequested = true;
            this.verificationCode = '';
            this.verificationError = '';
            this.verificationNotice = `A verification code was already sent to ${this.savedEmail}. Enter it below or request a new one when the timer ends.`;
            this.startCountdown(retryAfter);
            return;
          }

          this.verificationError = this.errorMessage(
            error,
            'Please wait before requesting another code.'
          );
          this.feedbackService.showFeedback(this.verificationError, true);
          this.startCountdown(retryAfter);
          return;
        }

        this.verificationError = this.errorMessage(error, 'Failed to send verification code.');
        this.feedbackService.showFeedback(this.verificationError, true);
      }
    });
  }

  private enterCodeEntry(resendAfterSeconds: number, notice: string): void {
    this.codeRequested = true;
    this.verificationCode = '';
    this.verificationError = '';
    this.verificationNotice = notice;
    this.startCountdown(resendAfterSeconds);
  }

  private applySettings(settings: UserSettings): void {
    const email = settings.email ?? '';

    this.settings = settings;
    this.savedEmail = email.trim().toLowerCase();
    this.email = email;
  }

  private resetVerificationFlow(): void {
    this.stopCountdown();
    this.codeRequested = false;
    this.verificationCode = '';
    this.resendSeconds = 0;
    this.verificationNotice = '';
    this.verificationError = '';
  }

  private startCountdown(seconds: number): void {
    this.stopCountdown();
    this.resendSeconds = Math.max(0, Math.ceil(seconds));
    if (this.resendSeconds <= 0) {
      return;
    }

    this.countdownId = setInterval(() => {
      if (this.resendSeconds > 0) {
        this.resendSeconds -= 1;
      }
      if (this.resendSeconds <= 0) {
        this.stopCountdown();
      }
    }, 1000);
  }

  private stopCountdown(): void {
    if (this.countdownId !== null) {
      clearInterval(this.countdownId);
      this.countdownId = null;
    }
  }

  private isValidEmail(email: string): boolean {
    if (email.length === 0 || email.length > 254) {
      return false;
    }

    const at = email.lastIndexOf('@');
    if (at <= 0 || at === email.length - 1 || at > 64) {
      return false;
    }

    return /^[^\s@]+@[^\s@]+$/.test(email);
  }

  private positiveSeconds(value: unknown): number {
    const seconds = Number(value);
    return Number.isFinite(seconds) && seconds > 0 ? Math.ceil(seconds) : 0;
  }

  private httpStatus(error: unknown): number | null {
    const httpError = error as HttpErrorResponse;
    return typeof httpError?.status === 'number' ? httpError.status : null;
  }

  private errorBody(error: unknown): Record<string, unknown> | null {
    const httpError = error as HttpErrorResponse;
    const body = httpError?.error;
    return body && typeof body === 'object' ? (body as Record<string, unknown>) : null;
  }

  private errorMessage(error: unknown, fallback: string): string {
    const serverError = this.errorBody(error)?.['error'];
    return typeof serverError === 'string' && serverError.trim() ? serverError : fallback;
  }
}
