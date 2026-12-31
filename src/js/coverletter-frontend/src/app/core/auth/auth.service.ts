import { Injectable, inject } from '@angular/core';
import { HttpClient, HttpHeaders } from '@angular/common/http';
import { Router } from '@angular/router';
import { Observable } from 'rxjs';
import {
  AuthConfigResponse,
  AuthOTPRequestResponse,
  AuthTokenResponse,
  PasswordLoginRequest,
} from '../../shared/models/models';

@Injectable({
  providedIn: 'root'
})
export class AuthService {
  private readonly router = inject(Router);
  private readonly http = inject(HttpClient);
  private readonly tokenStorageKey = 'token';

  getToken(): string | null {
    return localStorage.getItem(this.tokenStorageKey);
  }

  setToken(token: string): void {
    localStorage.setItem(this.tokenStorageKey, token);
  }

  getHeaders(): HttpHeaders {
    const token = this.getToken();
    return token
      ? new HttpHeaders().set('Authorization', `Bearer ${token}`)
      : new HttpHeaders();
  }

  getAuthConfig(): Observable<AuthConfigResponse> {
    return this.http.get<AuthConfigResponse>('/api/auth/config');
  }

  requestOtp(email: string): Observable<AuthOTPRequestResponse> {
    return this.http.post<AuthOTPRequestResponse>('/api/auth/otp/request', { email });
  }

  verifyOtpCode(email: string, code: string): Observable<AuthTokenResponse> {
    return this.http.post<AuthTokenResponse>('/api/auth/otp/verify', { email, code });
  }

  verifyOtpLink(token: string): Observable<AuthTokenResponse> {
    return this.http.post<AuthTokenResponse>('/api/auth/otp/verify-link', { token });
  }

  loginWithPassword(request: PasswordLoginRequest): Observable<AuthTokenResponse> {
    return this.http.post<AuthTokenResponse>('/api/login', request);
  }

  isAuthenticated(): boolean {
    return Boolean(this.getToken());
  }

  getSubject(): string | null {
    const payload = this.getTokenPayload();
    const sub = payload?.['sub'];
    return typeof sub === 'string' && sub.trim() ? sub.trim() : null;
  }

  private getTokenPayload(): Record<string, unknown> | null {
    const token = this.getToken();
    if (!token) {
      return null;
    }

    const parts = token.split('.');
    if (parts.length !== 3) {
      return null;
    }

    try {
      const base64 = parts[1].replace(/-/g, '+').replace(/_/g, '/');
      const padded = base64.padEnd(base64.length + (4 - (base64.length % 4)) % 4, '=');
      return JSON.parse(atob(padded)) as Record<string, unknown>;
    } catch {
      return null;
    }
  }

  // Client-side navigation hint only; the API validates the token and admin role.
  isAdmin(): boolean {
    return this.getTokenPayload()?.['role'] === 'admin';
  }

  logout(redirectToLogin = true): void {
    localStorage.removeItem(this.tokenStorageKey);
    if (redirectToLogin) {
      void this.router.navigate(['/login']);
    }
  }
}