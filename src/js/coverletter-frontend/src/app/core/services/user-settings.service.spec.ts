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
});
