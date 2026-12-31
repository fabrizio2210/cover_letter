/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { ActivatedRoute, Router, UrlTree } from '@angular/router';
import { LoginVerifyComponent } from './login-verify.component';

describe('LoginVerifyComponent', () => {
  let http: HttpTestingController;
  let routerSpy: jasmine.SpyObj<Router>;
  let token: string | null;

  function createComponent(): ComponentFixture<LoginVerifyComponent> {
    TestBed.configureTestingModule({
      imports: [LoginVerifyComponent],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: Router, useValue: routerSpy },
        {
          provide: ActivatedRoute,
          useValue: { snapshot: { queryParamMap: { get: () => token } } },
        },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    const fixture = TestBed.createComponent(LoginVerifyComponent);
    fixture.detectChanges();
    return fixture;
  }

  beforeEach(() => {
    routerSpy = jasmine.createSpyObj('Router', ['navigate', 'createUrlTree', 'serializeUrl']);
    routerSpy.navigate.and.returnValue(Promise.resolve(true));
    routerSpy.createUrlTree.and.returnValue({} as UrlTree);
    routerSpy.serializeUrl.and.returnValue('/login');
    token = 'magic-token';
    localStorage.clear();
  });

  afterEach(() => {
    http.verify();
    localStorage.clear();
  });

  it('removes the token from the URL before redeeming and signs in', () => {
    const fixture = createComponent();

    expect(routerSpy.navigate).toHaveBeenCalledWith([], {
      relativeTo: jasmine.anything(),
      replaceUrl: true,
      queryParams: {},
    });
    expect(fixture.componentInstance.state).toBe('loading');

    const request = http.expectOne('/api/auth/otp/verify-link');
    expect(request.request.body).toEqual({ token: 'magic-token' });
    request.flush({ token: 'jwt-token' });

    expect(localStorage.getItem('token')).toBe('jwt-token');
    expect(routerSpy.navigate).toHaveBeenCalledWith(['/dashboard'], { replaceUrl: true });
  });

  it('shows invalid immediately when the token is missing without calling the API', () => {
    token = '   ';
    const fixture = createComponent();

    expect(fixture.componentInstance.state).toBe('invalid');
    expect(fixture.nativeElement.textContent).toContain('invalid or has expired');
    http.expectNone('/api/auth/otp/verify-link');
  });

  it('maps a rejected link to the invalid state', () => {
    const fixture = createComponent();
    http.expectOne('/api/auth/otp/verify-link').flush(
      { error: 'Invalid or expired sign-in link' },
      { status: 400, statusText: 'Bad Request' },
    );
    fixture.detectChanges();

    expect(fixture.componentInstance.state).toBe('invalid');
    expect(fixture.nativeElement.textContent).toContain('invalid or has expired');
  });

  it('shows a temporary error for service failures', () => {
    const fixture = createComponent();
    http.expectOne('/api/auth/otp/verify-link').flush(
      { error: 'Authentication service temporarily unavailable' },
      { status: 503, statusText: 'Service Unavailable' },
    );
    fixture.detectChanges();

    expect(fixture.componentInstance.state).toBe('temporary');
    expect(fixture.nativeElement.textContent).toContain('temporarily unavailable');
  });
});
