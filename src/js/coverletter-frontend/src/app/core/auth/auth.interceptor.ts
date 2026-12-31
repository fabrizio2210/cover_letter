import { inject } from '@angular/core';
import { HttpErrorResponse, HttpInterceptorFn } from '@angular/common/http';
import { catchError, throwError } from 'rxjs';
import { AuthService } from './auth.service';

export const authInterceptor: HttpInterceptorFn = (req, next) => {
  const authService = inject(AuthService);
  const token = authService.getToken();
  const isPublicAuthRequest = PUBLIC_AUTH_PATHS.has(req.url.split(/[?#]/, 1)[0]);

  const request = token && !req.headers.has('Authorization') && !isPublicAuthRequest
    ? req.clone({
        setHeaders: {
          Authorization: `Bearer ${token}`
        }
      })
    : req;

  return next(request).pipe(
    catchError((error: HttpErrorResponse) => {
      if (error.status === 401 && !isPublicAuthRequest) {
        authService.logout();
      }

      return throwError(() => error);
    })
  );
};
const PUBLIC_AUTH_PATHS = new Set([
  '/api/login',
  '/api/admin/login',
  '/api/auth/config',
  '/api/auth/otp/request',
  '/api/auth/otp/verify',
  '/api/auth/otp/verify-link',
]);
