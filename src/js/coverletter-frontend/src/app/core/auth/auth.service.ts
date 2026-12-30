import { Injectable, inject } from '@angular/core';
import { HttpHeaders } from '@angular/common/http';
import { Router } from '@angular/router';

@Injectable({
  providedIn: 'root'
})
export class AuthService {
  private readonly router = inject(Router);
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

  isAuthenticated(): boolean {
    return Boolean(this.getToken());
  }

  // Client-side navigation hint only; the API validates the token and admin role.
  isAdmin(): boolean {
    const token = this.getToken();
    if (!token) {
      return false;
    }

    const parts = token.split('.');
    if (parts.length !== 3) {
      return false;
    }

    try {
      const base64 = parts[1].replace(/-/g, '+').replace(/_/g, '/');
      const padded = base64.padEnd(base64.length + (4 - (base64.length % 4)) % 4, '=');
      const payload = JSON.parse(atob(padded)) as { role?: unknown };
      return payload.role === 'admin';
    } catch {
      return false;
    }
  }

  logout(redirectToLogin = true): void {
    localStorage.removeItem(this.tokenStorageKey);
    if (redirectToLogin) {
      void this.router.navigate(['/login']);
    }
  }
}