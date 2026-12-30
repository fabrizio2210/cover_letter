/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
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

  const emptySettings: UserSettings = {
    email: '',
    email_verified: false,
    email_verified_at: null,
  };

  beforeEach(() => {
    settingsServiceSpy = jasmine.createSpyObj('UserSettingsService', [
      'getSettings',
      'updateEmail',
      'removeEmail',
    ]);
    settingsServiceSpy.getSettings.and.returnValue(of(savedSettings));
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

  it('loads and displays the saved email without exposing verification actions', () => {
    fixture.detectChanges();

    expect(settingsServiceSpy.getSettings).toHaveBeenCalled();
    expect(component.loading).toBeFalse();
    expect(component.savedEmail).toBe('owner@example.com');
    expect(component.email).toBe('owner@example.com');
    expect(component.canSave).toBeFalse();

    const text = fixture.nativeElement.textContent as string;
    expect(text).toContain('owner@example.com');
    expect(text).toContain('Not verified');
    expect(text).toContain('Email verification is not available yet.');
    expect(buttonLabels()).toEqual(['Save email', 'Remove email']);
  });

  it('shows an empty state without a remove action when no email is saved', () => {
    settingsServiceSpy.getSettings.and.returnValue(of(emptySettings));
    fixture.detectChanges();

    const text = fixture.nativeElement.textContent as string;
    expect(component.hasStoredEmail).toBeFalse();
    expect(text).toContain('No email address saved yet.');
    expect(buttonLabels()).toEqual(['Save email']);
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

  it('saves the normalized email and applies the server response', () => {
    const updatedSettings: UserSettings = {
      ...savedSettings,
      email: 'new.owner@example.com',
      updated_at: { seconds: 3, nanos: 0 },
    };
    settingsServiceSpy.updateEmail.and.returnValue(of(updatedSettings));
    fixture.detectChanges();

    component.email = '  New.Owner@Example.COM  ';
    component.save();
    fixture.detectChanges();

    expect(settingsServiceSpy.updateEmail).toHaveBeenCalledWith('new.owner@example.com');
    expect(component.savedEmail).toBe('new.owner@example.com');
    expect(component.email).toBe('new.owner@example.com');
    expect(component.saving).toBeFalse();
    expect(component.fieldError).toBe('');
    expect(component.canSave).toBeFalse();
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email saved.');
  });

  it('keeps the entered email and shows the server error when saving fails', () => {
    settingsServiceSpy.updateEmail.and.returnValue(
      throwError(() => ({ error: { error: 'Invalid email address' } }))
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
    expect(feedbackServiceSpy.showFeedback).toHaveBeenCalledWith('Email removed.');
    expect(fixture.nativeElement.textContent).toContain('No email address saved yet.');
  });

  it('keeps the saved email when removal fails', () => {
    settingsServiceSpy.removeEmail.and.returnValue(
      throwError(() => ({ error: { error: 'Failed to remove email' } }))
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
});
