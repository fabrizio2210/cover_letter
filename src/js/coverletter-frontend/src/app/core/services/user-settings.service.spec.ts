/// <reference types="jasmine" />

import { TestBed } from '@angular/core/testing';
import { HttpClientTestingModule, HttpTestingController } from '@angular/common/http/testing';
import { UserSettingsService } from './user-settings.service';
import { UserSettings } from '../../shared/models/models';

describe('UserSettingsService', () => {
  let service: UserSettingsService;
  let httpMock: HttpTestingController;

  const settings: UserSettings = {
    email: 'owner@example.com',
    email_verified: false,
    email_verified_at: null,
  };

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [HttpClientTestingModule],
      providers: [UserSettingsService],
    });

    service = TestBed.inject(UserSettingsService);
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    httpMock.verify();
  });

  it('getSettings calls GET /api/settings', () => {
    let result: UserSettings | undefined;
    service.getSettings().subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/settings');
    expect(req.request.method).toBe('GET');
    req.flush(settings);

    expect(result).toEqual(settings);
  });

  it('updateEmail calls PUT /api/settings/email with the email payload', () => {
    let result: UserSettings | undefined;
    service.updateEmail('new@example.com').subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/settings/email');
    expect(req.request.method).toBe('PUT');
    expect(req.request.body).toEqual({ email: 'new@example.com' });
    req.flush({ ...settings, email: 'new@example.com' });

    expect(result?.email).toBe('new@example.com');
  });

  it('removeEmail calls DELETE /api/settings/email', () => {
    let result: UserSettings | undefined;
    service.removeEmail().subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/settings/email');
    expect(req.request.method).toBe('DELETE');
    req.flush({ email: '', email_verified: false, email_verified_at: null });

    expect(result?.email).toBe('');
  });

  it('sendEmailVerificationCode calls POST /api/settings/email/verification-code', () => {
    let result: unknown;
    service.sendEmailVerificationCode().subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/settings/email/verification-code');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({});
    req.flush({ resend_after_seconds: 60, expires_in_seconds: 600, verification_pending: true });

    expect(result).toEqual({
      resend_after_seconds: 60,
      expires_in_seconds: 600,
      verification_pending: true,
    });
  });

  it('verifyEmail calls POST /api/settings/email/verify with the code', () => {
    let result: UserSettings | undefined;
    service.verifyEmail('042137').subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/settings/email/verify');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ code: '042137' });
    req.flush({ ...settings, email_verified: true });

    expect(result?.email_verified).toBeTrue();
  });
});
