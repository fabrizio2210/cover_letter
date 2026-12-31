/// <reference types="jasmine" />

import { ComponentFixture, TestBed, discardPeriodicTasks, fakeAsync, tick } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Router } from '@angular/router';
import { LoginComponent, normalizeLoginEmail } from './login.component';

describe('LoginComponent', () => {
  let fixture: ComponentFixture<LoginComponent>;
  let component: LoginComponent;
  let http: HttpTestingController;
  let routerSpy: jasmine.SpyObj<Router>;

  beforeEach(() => {
    routerSpy = jasmine.createSpyObj('Router', ['navigate']);
    routerSpy.navigate.and.returnValue(Promise.resolve(true));
    TestBed.configureTestingModule({
      imports: [LoginComponent],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: Router, useValue: routerSpy },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    fixture = TestBed.createComponent(LoginComponent);
    component = fixture.componentInstance;
    localStorage.clear();
  });

  afterEach(() => {
    fixture.destroy();
    http.verify();
    localStorage.clear();
  });

  function finishConfig(enabled: boolean): void {
    fixture.detectChanges();
    http.expectOne('/api/auth/config').flush({ password_login_enabled: enabled });
    fixture.detectChanges();
  }

  it('validates and normalizes email addresses', () => {
    expect(normalizeLoginEmail(' Owner@Example.COM ')).toBe('owner@example.com');
    expect(normalizeLoginEmail('not-an-email')).toBeNull();
    expect(normalizeLoginEmail('a@b@example.com')).toBeNull();
    expect(normalizeLoginEmail(`${'a'.repeat(65)}@example.com`)).toBeNull();
  });

  it('hides password login unless the config enables it', () => {
    finishConfig(false);
    expect(fixture.nativeElement.textContent).not.toContain('Sign in with password');

    component.switchMode('otp');
    component.mode = 'otp';
  });

  it('shows password login when enabled and submits email and password', () => {
    finishConfig(true);
    expect(fixture.nativeElement.textContent).toContain('Sign in with password');

    component.email = ' Owner@Example.com ';
    component.switchMode('password');
    component.password = 'secret';
    fixture.detectChanges();
    component.submitPassword();

    const request = http.expectOne('/api/login');
    expect(request.request.method).toBe('POST');
    expect(request.request.body).toEqual({ email: 'owner@example.com', password: 'secret' });
    request.flush({ token: 'user-token' });

    expect(localStorage.getItem('token')).toBe('user-token');
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard']);
  });

  it('uses a generic error for rejected password credentials', () => {
    finishConfig(true);
    component.email = 'owner@example.com';
    component.password = 'wrong';
    component.switchMode('password');
    component.submitPassword();
    http.expectOne('/api/login').flush({ error: 'Unauthorized' }, { status: 401, statusText: 'Unauthorized' });

    expect(component.error).toBe('Invalid email or password.');
    expect(component.error).not.toContain('owner@example.com');
  });

  it('requests an OTP, enters confirmation and hides the code input by default', fakeAsync(() => {
    finishConfig(false);
    component.email = ' Owner@Example.com ';
    component.submitEmail();

    const request = http.expectOne('/api/auth/otp/request');
    expect(request.request.body).toEqual({ email: 'owner@example.com' });
    request.flush({ resend_after_seconds: 60, expires_in_seconds: 600 });
    fixture.detectChanges();

    expect(component.step).toBe('confirmation');
    expect(component.resendRemaining).toBe(60);
    expect(fixture.nativeElement.querySelector('#sign-in-code')).toBeNull();
    expect(fixture.nativeElement.textContent).toContain('Use the code provided instead');
    tick(1000);
    expect(component.resendRemaining).toBe(59);
    discardPeriodicTasks();
  }));

  it('reveals the code input, sanitizes digits and verifies the code', fakeAsync(() => {
    finishConfig(false);
    component.email = 'owner@example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush({ resend_after_seconds: 0, expires_in_seconds: 600 });

    component.revealCodeInput();
    fixture.detectChanges();
    const input = fixture.nativeElement.querySelector('#sign-in-code') as HTMLInputElement;
    expect(input).not.toBeNull();
    input.value = '12ab34';
    component.onCodeInput({ target: input } as unknown as Event);
    expect(component.code).toBe('1234');

    input.value = '123456';
    component.onCodeInput({ target: input } as unknown as Event);
    component.verifyCode();
    const request = http.expectOne('/api/auth/otp/verify');
    expect(request.request.body).toEqual({ email: 'owner@example.com', code: '123456' });
    request.flush({ token: 'verified-token' });

    expect(localStorage.getItem('token')).toBe('verified-token');
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard']);
    expect(localStorage.getItem('code')).toBeNull();
  }));

  it('clears the code and keeps the fallback open after a 400 response', fakeAsync(() => {
    finishConfig(false);
    component.email = 'owner@example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush({ resend_after_seconds: 0, expires_in_seconds: 600 });
    component.revealCodeInput();
    component.code = '123456';
    component.verifyCode();
    http.expectOne('/api/auth/otp/verify').flush(
      { error: 'Invalid or expired sign-in code' },
      { status: 400, statusText: 'Bad Request' },
    );

    expect(component.showCode).toBeTrue();
    expect(component.code).toBe('');
    expect(component.error).toBe('Invalid or expired sign-in code');
  }));

  it('collapses the fallback after exhausting code attempts', fakeAsync(() => {
    finishConfig(false);
    component.email = 'owner@example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush({ resend_after_seconds: 0, expires_in_seconds: 600 });
    component.revealCodeInput();
    component.code = '123456';
    component.verifyCode();
    http.expectOne('/api/auth/otp/verify').flush(
      { error: 'Too many attempts. Request a new sign-in email.' },
      { status: 429, statusText: 'Too Many Requests' },
    );

    expect(component.showCode).toBeFalse();
    expect(component.code).toBe('');
    expect(component.error).toContain('Too many attempts');
  }));

  it('moves to confirmation and applies the server retry delay on a 429 request', fakeAsync(() => {
    finishConfig(false);
    component.email = 'owner@example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush(
      {
        error: 'Please wait before requesting another sign-in email',
        retry_after_seconds: 45,
      },
      { status: 429, statusText: 'Too Many Requests' },
    );

    expect(component.step).toBe('confirmation');
    expect(component.resendRemaining).toBe(45);
    expect(component.error).toContain('Please wait');
    tick(45000);
    expect(component.resendRemaining).toBe(0);
  }));

  it('keeps the email and inline error on a request failure', () => {
    finishConfig(false);
    component.email = 'Owner@Example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush(
      { error: 'Authentication service temporarily unavailable' },
      { status: 503, statusText: 'Service Unavailable' },
    );

    expect(component.step).toBe('email');
    expect(component.email).toBe('owner@example.com');
    expect(component.error).toBe('Authentication service temporarily unavailable');
  });

  it('resending clears a previously entered code', fakeAsync(() => {
    finishConfig(false);
    component.email = 'owner@example.com';
    component.submitEmail();
    http.expectOne('/api/auth/otp/request').flush({ resend_after_seconds: 0, expires_in_seconds: 600 });
    component.revealCodeInput();
    component.code = '123456';
    component.resendEmail();
    http.expectOne('/api/auth/otp/request').flush({ resend_after_seconds: 60, expires_in_seconds: 600 });

    expect(component.code).toBe('');
    expect(component.notice).toContain('Previous ones no longer work');
    expect(component.resendRemaining).toBe(60);
    discardPeriodicTasks();
  }));

  it('does not request OTP for an invalid email', () => {
    finishConfig(false);
    component.email = 'invalid';
    component.submitEmail();
    expect(component.error).toBe('Enter a valid email address.');
  });
});
