import { Injectable, inject } from '@angular/core';
import { HttpClient } from '@angular/common/http';
import { Observable } from 'rxjs';
import { EmailVerificationCodeResponse, UserSettings } from '../../shared/models/models';

@Injectable({
  providedIn: 'root'
})
export class UserSettingsService {
  private readonly http = inject(HttpClient);
  private readonly settingsUrl = '/api/settings';

  getSettings(): Observable<UserSettings> {
    return this.http.get<UserSettings>(this.settingsUrl);
  }

  updateEmail(email: string): Observable<UserSettings> {
    return this.http.put<UserSettings>(`${this.settingsUrl}/email`, { email });
  }

  removeEmail(): Observable<UserSettings> {
    return this.http.delete<UserSettings>(`${this.settingsUrl}/email`);
  }

  sendEmailVerificationCode(): Observable<EmailVerificationCodeResponse> {
    return this.http.post<EmailVerificationCodeResponse>(
      `${this.settingsUrl}/email/verification-code`,
      {}
    );
  }

  verifyEmail(code: string): Observable<UserSettings> {
    return this.http.post<UserSettings>(`${this.settingsUrl}/email/verify`, { code });
  }
}
