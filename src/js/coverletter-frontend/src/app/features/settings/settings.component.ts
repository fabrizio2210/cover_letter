import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { FormsModule } from '@angular/forms';
import { FeedbackService } from '../../core/services/feedback.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import { UserSettings } from '../../shared/models/models';

@Component({
  selector: 'app-settings',
  standalone: true,
  imports: [CommonModule, FormsModule],
  templateUrl: './settings.component.html',
  styleUrls: ['./settings.component.css']
})
export class SettingsComponent implements OnInit {
  private readonly userSettingsService = inject(UserSettingsService);
  private readonly feedbackService = inject(FeedbackService);

  settings: UserSettings | null = null;
  email = '';
  savedEmail = '';

  loading = true;
  loadFailed = false;
  saving = false;
  removing = false;
  fieldError = '';

  ngOnInit(): void {
    this.loadSettings();
  }

  get normalizedEmail(): string {
    return this.email.trim().toLowerCase();
  }

  get hasStoredEmail(): boolean {
    return this.savedEmail.length > 0;
  }

  get canSave(): boolean {
    return !this.loading
      && !this.loadFailed
      && !this.isBusy
      && this.emailChanged
      && this.isValidEmail(this.normalizedEmail);
  }

  get isBusy(): boolean {
    return this.saving || this.removing;
  }

  loadSettings(): void {
    this.loading = true;
    this.loadFailed = false;
    this.fieldError = '';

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

  private applySettings(settings: UserSettings): void {
    const email = settings.email ?? '';

    this.settings = settings;
    this.savedEmail = email.trim().toLowerCase();
    this.email = email;
  }

  private get emailChanged(): boolean {
    return this.normalizedEmail !== this.savedEmail;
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

  private errorMessage(error: unknown, fallback: string): string {
    const httpError = error as HttpErrorResponse;
    const serverError = httpError?.error?.error;
    return typeof serverError === 'string' && serverError.trim() ? serverError : fallback;
  }
}
