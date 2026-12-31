import { Injectable, inject } from '@angular/core';
import { HttpClient } from '@angular/common/http';
import { Observable } from 'rxjs';
import {
  CreateJobAlertRequest,
  JobAlert,
  UpdateJobAlertRequest
} from '../../shared/models/models';

@Injectable({
  providedIn: 'root'
})
export class JobAlertsService {
  private readonly http = inject(HttpClient);
  private readonly alertsUrl = '/api/job-alerts';

  listAlerts(): Observable<JobAlert[]> {
    return this.http.get<JobAlert[]>(this.alertsUrl);
  }

  createAlert(payload: CreateJobAlertRequest): Observable<JobAlert> {
    return this.http.post<JobAlert>(this.alertsUrl, payload);
  }

  updateAlert(id: string, payload: UpdateJobAlertRequest): Observable<JobAlert> {
    return this.http.put<JobAlert>(`${this.alertsUrl}/${encodeURIComponent(id)}`, payload);
  }

  deleteAlert(id: string): Observable<{ message: string }> {
    return this.http.delete<{ message: string }>(`${this.alertsUrl}/${encodeURIComponent(id)}`);
  }
}
