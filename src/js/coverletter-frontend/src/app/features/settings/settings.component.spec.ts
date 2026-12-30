/// <reference types="jasmine" />

import { HttpErrorResponse } from '@angular/common/http';
import { ComponentFixture, TestBed, fakeAsync, tick } from '@angular/core/testing';
import { of, throwError } from 'rxjs';
import { FeedbackService } from '../../core/services/feedback.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import { UserSettings } from '../../shared/models/models';
import { SettingsComponent } from './settings.component';

describe('SettingsComponent', () => {
  let component: SettingsComponent;
  let fixture: ComponentFixture<SettingsComponent>;
  let settingsServiceSpy: jasmine.SpyObj<UserSettingsService>;
  let feedbackServiceSpy: jasmine.SpyObj<FeedbackService>;

  const savedSettings: UserSettings = {
    email: 'owner@example.com',
    email_verified: false,
    email_verified_at: null,
    created_at: { seconds: 1, nanos: 0 },
    updated_at: { seconds: 2, nanos: 0 },
  };

  const verifiedSettings: UserSettings = {
    ...savedSettings,
    email_verified: true,
    email_verified_at: { seconds: 3, nanos: 0 },
    updated_at: { seconds: 3, nanos: 0 },
  };

  const emptySettings: UserSettings = {
    email: '',
    email_verified: false,
    email_verified_at: null,
  };

  const codeSentResponse = {
    resend_after_seconds: 0,
    expires_in_seconds: 600,
    verification_pending: true,
  };

  beforeEach(() => {
    settingsServiceSpy = jasmine.createSpyObj('UserSettingsService', [
      'getSettings',
      'updateEmail',
      'removeEmail',
      'sendEmailVerificationCode',
      'verifyEmail',
    ]);
    settingsServiceSpy.getSettings.and.returnValue(of(savedSettings));
    settingsServiceSpy.sendEmailVerificationCode.and.returnValue(of(codeSentResponse));
    settingsServiceSpy.verifyEmail.and.returnValue(of(verifiedSettings));
    feedbackServiceSpy = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    TestBed.configureTestingModule({
      imports: [SettingsComponent],
      providers: [
        { provide: UserSettingsService, useValue: settingsServiceSpy },
        { provide: FeedbackService, useValue: feedbackServiceSpy },
      ],
    });

    fixture = TestBed.createComponent(SettingsComponent);
    component = fixture.componentInstance;
  });

  function buttonLabels(): string[] {
    return Array.from(
      fixture.nativeElement.querySelectorAll('button') as NodeListOf<HTMLButtonElement>
    ).map((button) => (button.textContent ?? '').trim());
  }

  function httpFailure(status: number, body: Record<string, unknown>): HttpErrorResponse {
    return new HttpErrorResponse({ status, error: body, url: '/api/settings' });
  }

  it('loads the saved unverified email and offers verification without exposing a code', () => {
    fixture.detectChanges();

    expect(settingsServiceSpy.getSettings).toHaveBeenCalled();
    expect(component.loading).toBeFalse();
    expect(component.savedEmail).toBe('owner@example.com');
    expect(component.email).toBe('owner@example.com');
    expect(component.canSave).toBeFalse();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('owner@example.com');
    expect(text).toContain('Not verified');
    expect(text).toContain('Email verification');
    expect(text).not.toContain('042137');
    expect(buttonLabels()).toEqual(['Send verification code', 'Save email', 'Remove email']);
  });

  it('shows an empty state without verification or remove actions when no email is saved', () => {
    settingsServiceSpy.getSettings.and.returnValue(of(emptySettings));
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(component.hasStoredEmail).toBeFalse();
    expect(text).toContain('No email address saved yet.');
    expect(text).not.toContain('Email verification');
    expect(buttonLabels()).toEqual(['Save email']);
  });

  it('shows Verified and hides verification controls for a verified email', () => {
    settingsServiceSpy.getSettings.and.returnValue(of(verifiedSettings));
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(component.isVerified).toBeTrue();
    expect(text).toContain('Verified');
    expect(text).not.toContain('Send verification code');
    expect(buttonLabels()).toEqual(['Save email', 'Remove email']);
  });

  it('enables saving only for a changed, valid email', () => {
    fixture.detectChanges();

    component.email = '  OWNER@EXAMPLE.COM  ';
    expect(component.normalizedEmail).toBe('owner@example.com');
    expect(component.canSave).toBeFalse();

    component.email = 'not-an-email';
    expect(component.canSave).toBeFalse();

    component.email = '  New.Owner@Example.COM  ';
    expect(component.canSave).toBeTrue();
  });

  it('saves the normalized email and resets any in-progress verification', () => {
    const updatedSettings: UserSettings = {
      ...savedSettings,
      email: 'new.owner@example.com',
      updated_at: { seconds: 3, nanos: 0 },
    };
    settingsServiceSpy.updateEmail.and.returnValue(of(updatedSettings));
    fixture.detectChanges();

    component.sendCode();
    expect(component.codeRequested).toBeTrue();
    component.email = '  New.Owner@Example.COM  ';
    component.save();
    fixture.detectChanges();

    expect(settingsServiceSpy.updateEmail).toHaveBeenCalledWith('new.owner@example.com');
    expect(component.savedEmail).toBe('new.owner@example.com');
    expect(component.email).toBe('new.owner@example.com');
    expect(component.saving).toBeFalse();
    expect(component.codeRequested).toBeFalse();
    expect(component.verificationCode).toBe('');
    expect(component.verificationNotice).toBe('');
    expect(component.canSave).toBeFalse();
    expect(fixture.nativeElement.querySelector('#verification-code')).toBeNull();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email saved.');
  });

  it('keeps the entered email and shows the server error when saving fails', () => {
    settingsServiceSpy.updateEmail.and.returnValue(
      throwError(() => httpFailure(400, { error: 'Invalid email address' }))
    );
    fixture.detectChanges();

    component.email = 'new@example.com';
    component.save();
    fixture.detectChanges();

    expect(component.email).toBe('new@example.com');
    expect(component.savedEmail).toBe('owner@example.com');
    expect(component.saving).toBeFalse();
    expect(component.fieldError).toBe('Invalid email address');
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Invalid email address', true);
    expect(fixture.nativeElement.textContent).toContain('Invalid email address');
  });

  it('removes the saved email and returns to the empty state', () => {
    settingsServiceSpy.removeEmail.and.returnValue(of(emptySettings));
    fixture.detectChanges();

    component.remove();
    fixture.detectChanges();

    expect(settingsServiceSpy.removeEmail).toHaveBeenCalled();
    expect(component.savedEmail).toBe('');
    expect(component.email).toBe('');
    expect(component.hasStoredEmail).toBeFalse();
    expect(component.removing).toBeFalse();
    expect(component.codeRequested).toBeFalse();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email removed.');
    expect(fixture.nativeElement.textContent).toContain('No email address saved yet.');
  });

  it('keeps the saved email when removal fails', () => {
    settingsServiceSpy.removeEmail.and.returnValue(
      throwError(() => httpFailure(500, { error: 'Failed to remove email' }))
    );
    fixture.detectChanges();

    component.remove();
    fixture.detectChanges();

    expect(component.savedEmail).toBe('owner@example.com');
    expect(component.email).toBe('owner@example.com');
    expect(component.removing).toBeFalse();
    expect(component.fieldError).toBe('Failed to remove email');
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Failed to remove email', true);
  });

  it('hides the form after a load failure and retries on demand', () => {
    settingsServiceSpy.getSettings.and.returnValues(
      throwError(() => new Error('network error')),
      of(savedSettings)
    );
    fixture.detectChanges();

    expect(component.loadFailed).toBeTrue();
    expect(component.loading).toBeFalse();
    expect(fixture.nativeElement.querySelector('form')).toBeNull();
    expect(fixture.nativeElement.textContent).toContain("We couldn't load your settings");

    component.loadSettings();
    fixture.detectChanges();

    expect(settingsServiceSpy.getSettings).toHaveBeenCalledTimes(2);
    expect(component.loadFailed).toBeFalse();
    expect(component.savedEmail).toBe('owner@example.com');
    expect(fixture.nativeElement.querySelector('form')).not.toBeNull();
  });

  it('requests a code and shows the six-digit verification form', () => {
    fixture.detectChanges();

    component.sendCode();
    fixture.detectChanges();

    expect(settingsServiceSpy.sendEmailVerificationCode).toHaveBeenCalled();
    expect(component.codeRequested).toBeTrue();
    expect(component.verificationNotice).toContain('We sent a 6-digit code to owner@example.com.');
    expect(component.verificationCode).toBe('');
    const codeInput = fixture.nativeElement.querySelector(
      '#verification-code'
    ) as HTMLInputElement | null;
    expect(codeInput).not.toBeNull();
    expect(codeInput?.getAttribute('autocomplete')).toBe('one-time-code');
    expect(codeInput?.getAttribute('maxlength')).toBe('6');
    expect(buttonLabels()).toEqual(['Verify email', 'Resend code', 'Save email', 'Remove email']);
  });

  it('requests a new code on resend and clears the previously entered code', () => {
    fixture.detectChanges();
    component.sendCode();
    component.verificationCode = '042137';
    fixture.detectChanges();

    component.resendCode();
    fixture.detectChanges();

    expect(settingsServiceSpy.sendEmailVerificationCode).toHaveBeenCalledTimes(2);
    expect(component.verificationCode).toBe('');
    expect(component.verificationNotice).toContain('A new code was sent to owner@example.com.');
    expect(component.codeRequested).toBeTrue();
  });

  it('sanitizes the code, verifies it, and updates the page to Verified', () => {
    fixture.detectChanges();
    component.sendCode();
    fixture.detectChanges();

    component.verificationCode = '04a2137 9';
    component.onCodeChange();
    expect(component.verificationCode).toBe('042137');
    expect(component.canVerifyCode).toBeTrue();

    component.verifyCode();
    fixture.detectChanges();

    expect(settingsServiceSpy.verifyEmail).toHaveBeenCalledWith('042137');
    expect(component.verifyingCode).toBeFalse();
    expect(component.codeRequested).toBeFalse();
    expect(component.verificationCode).toBe('');
    expect(component.isVerified).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Verified');
    expect(fixture.nativeElement.querySelector('#verification-code')).toBeNull();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email verified.');
  });

  it('keeps code entry open, clears the code, and shows the error for an invalid code', () => {
    settingsServiceSpy.verifyEmail.and.returnValue(
      throwError(() => httpFailure(400, { error: 'Invalid or expired verification code' }))
    );
    fixture.detectChanges();
    component.sendCode();
    component.verificationCode = '000000';

    component.verifyCode();
    fixture.detectChanges();

    expect(component.codeRequested).toBeTrue();
    expect(component.verificationCode).toBe('');
    expect(component.verificationError).toBe('Invalid or expired verification code');
    expect(fixture.nativeElement.querySelector('#verification-code')).not.toBeNull();
    expect(fixture.nativeElement.textContent).toContain('Invalid or expired verification code');
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith(
      'Invalid or expired verification code',
      true
    );
  });

  it('returns to the send action after the attempt limit is reached', () => {
    settingsServiceSpy.verifyEmail.and.returnValue(
      throwError(() =>
        httpFailure(429, { error: 'Too many attempts. Request a new code.' })
      )
    );
    fixture.detectChanges();
    component.sendCode();
    component.verificationCode = '000000';

    component.verifyCode();
    fixture.detectChanges();

    expect(component.codeRequested).toBeFalse();
    expect(component.verificationCode).toBe('');
    expect(component.verificationNotice).toBe('');
    expect(component.verificationError).toBe('Too many attempts. Request a new code.');
    expect(component.resendSeconds).toBe(0);
    expect(component.canSendCode).toBeTrue();
    expect(fixture.nativeElement.querySelector('#verification-code')).toBeNull();
    expect(buttonLabels()).toContain('Send verification code');
  });

  it('counts down before allowing a resend', fakeAsync(() => {
    settingsServiceSpy.sendEmailVerificationCode.and.returnValue(
      of({ resend_after_seconds: 60, expires_in_seconds: 600, verification_pending: true })
    );
    fixture.detectChanges();

    component.sendCode();
    fixture.detectChanges();

    expect(component.resendSeconds).toBe(60);
    expect(component.canResendCode).toBeFalse();
    expect(fixture.nativeElement.textContent).toContain('Resend in 60s');

    tick(1000);
    fixture.detectChanges();
    expect(component.resendSeconds).toBe(59);
    expect(fixture.nativeElement.textContent).toContain('Resend in 59s');

    tick(59000);
    fixture.detectChanges();
    expect(component.resendSeconds).toBe(0);
    expect(component.canResendCode).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Resend code');

    fixture.destroy();
  }));

  it('opens code entry when the server reports an already pending challenge during cooldown', fakeAsync(() => {
    settingsServiceSpy.sendEmailVerificationCode.and.returnValue(
      throwError(() =>
        httpFailure(429, {
          error: 'Please wait before requesting another code',
          retry_after_seconds: 45,
          verification_pending: true,
        })
      )
    );
    fixture.detectChanges();

    component.sendCode();
    fixture.detectChanges();

    expect(component.codeRequested).toBeTrue();
    expect(component.resendSeconds).toBe(45);
    expect(component.verificationError).toBe('');
    expect(component.verificationNotice).toContain('A verification code was already sent');
    expect(fixture.nativeElement.querySelector('#verification-code')).not.toBeNull();
    expect(fixture.nativeElement.textContent).toContain('Resend in 45s');

    fixture.destroy();
  }));

  it('shows a retry timer without code entry when rate limited with no pending challenge', fakeAsync(() => {
    settingsServiceSpy.sendEmailVerificationCode.and.returnValue(
      throwError(() =>
        httpFailure(429, {
          error: 'Too many verification emails requested. Try again later',
          retry_after_seconds: 60,
          verification_pending: false,
        })
      )
    );
    fixture.detectChanges();

    component.sendCode();
    fixture.detectChanges();

    expect(component.codeRequested).toBeFalse();
    expect(component.resendSeconds).toBe(60);
    expect(component.canSendCode).toBeFalse();
    expect(component.verificationError).toContain('Too many verification emails');
    expect(fixture.nativeElement.textContent).toContain('Try again in 60s');
    expect(fixture.nativeElement.querySelector('#verification-code')).toBeNull();

    tick(60000);
    fixture.detectChanges();
    expect(component.resendSeconds).toBe(0);
    expect(component.canSendCode).toBeTrue();

    fixture.destroy();
  }));

  it('refreshes settings after an already-verified conflict', () => {
    settingsServiceSpy.getSettings.and.returnValues(of(savedSettings), of(verifiedSettings));
    settingsServiceSpy.sendEmailVerificationCode.and.returnValue(
      throwError(() => httpFailure(409, { error: 'Email is already verified' }))
    );
    fixture.detectChanges();

    component.sendCode();
    fixture.detectChanges();

    expect(settingsServiceSpy.getSettings).toHaveBeenCalledTimes(2);
    expect(component.isVerified).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Verified');
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email is already verified', true);
  });

  it('disables verification while the email field has unsaved changes', () => {
    fixture.detectChanges();
    component.sendCode();
    fixture.detectChanges();

    component.email = 'new@example.com';
    component.onEmailChange();
    fixture.detectChanges();

    expect(component.email).toBe('new@example.com');
    expect(component.hasUnsavedEmailChanges).toBeTrue();
    expect(component.canVerifyCode).toBeFalse();
    expect(component.canResendCode).toBeFalse();
    expect(fixture.nativeElement.textContent).toContain(
      'Save your new email address before verifying it.'
    );
    const codeInput = fixture.nativeElement.querySelector(
      '#verification-code'
    ) as HTMLInputElement | null;
    expect(codeInput?.disabled).toBeTrue();
  });
});
