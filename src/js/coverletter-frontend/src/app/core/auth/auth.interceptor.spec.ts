/// <reference types="jasmine" />

import { TestBed } from '@angular/core/testing';
import { HttpClient, HttpErrorResponse, provideHttpClient, withInterceptors } from '@angular/common/http';
import { provideRouter } from '@angular/router';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { authInterceptor } from './auth.interceptor';

describe('authInterceptor', () => {
  let http: HttpClient;
  let controller: HttpTestingController;

  beforeEach(() => {
    localStorage.clear();
    TestBed.configureTestingModule({
      providers: [
        provideRouter([]),
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
      ],
    });
    http = TestBed.inject(HttpClient);
    controller = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    controller.verify();
    localStorage.clear();
  });

  const publicRequests: Array<[string, 'GET' | 'POST']> = [
    ['/api/login', 'POST'],
    ['/api/admin/login', 'POST'],
    ['/api/auth/config', 'GET'],
    ['/api/auth/otp/request', 'POST'],
    ['/api/auth/otp/verify', 'POST'],
    ['/api/auth/otp/verify-link', 'POST'],
  ];

  for (const [url, method] of publicRequests) {
    it(`does not attach a JWT or log out on 401 for ${method} ${url}`, () => {
      localStorage.setItem('token', 'stale-token');
      let status = 0;
      const request = method === 'GET' ? http.get(url) : http.post(url, {});
      request.subscribe({ error: (error: HttpErrorResponse) => (status = error.status) });
      const pending = controller.expectOne(url);
      expect(pending.request.headers.has('Authorization')).toBeFalse();
      pending.flush({}, { status: 401, statusText: 'Unauthorized' });
      expect(status).toBe(401);
      expect(localStorage.getItem('token')).toBe('stale-token');
    });
  }

  it('still attaches a JWT and logs out on 401 for protected requests', () => {
    localStorage.setItem('token', 'valid-token');
    let status = 0;
    const request = http.get('/api/settings');
    request.subscribe({ error: (error: HttpErrorResponse) => (status = error.status) });
    const pending = controller.expectOne('/api/settings');
    expect(pending.request.headers.get('Authorization')).toBe('Bearer valid-token');
    pending.flush({}, { status: 401, statusText: 'Unauthorized' });
    expect(status).toBe(401);
    expect(localStorage.getItem('token')).toBeNull();
  });
});
