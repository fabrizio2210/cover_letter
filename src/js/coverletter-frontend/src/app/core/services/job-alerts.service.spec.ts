/// <reference types="jasmine" />

import { TestBed } from '@angular/core/testing';
import { HttpClientTestingModule, HttpTestingController } from '@angular/common/http/testing';
import { JobAlertsService } from './job-alerts.service';
import { JobAlert, JobAlertFilter } from '../../shared/models/models';

describe('JobAlertsService', () => {
  let service: JobAlertsService;
  let httpMock: HttpTestingController;

  const filter: JobAlertFilter = {
    identity_id: 'identity-1',
    company_id: 'company-1',
    search: 'go',
    score_threshold: 3,
    min_preferences_met: 2,
    remote_only: true,
    hide_closed: true,
  };

  const alert: JobAlert = {
    id: 'alert-1',
    name: 'Go jobs',
    filter,
    cadence: 'daily',
    enabled: true,
    tracked_job_count: 3,
  };

  beforeEach(() => {
    TestBed.configureTestingModule({
      imports: [HttpClientTestingModule],
      providers: [JobAlertsService],
    });
    service = TestBed.inject(JobAlertsService);
    httpMock = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    httpMock.verify();
  });

  it('listAlerts calls GET /api/job-alerts', () => {
    let result: JobAlert[] | undefined;
    service.listAlerts().subscribe((alerts) => (result = alerts));

    const req = httpMock.expectOne('/api/job-alerts');
    expect(req.request.method).toBe('GET');
    req.flush([alert]);

    expect(result).toEqual([alert]);
  });

  it('createAlert posts the name, filter, and cadence', () => {
    let result: JobAlert | undefined;
    service.createAlert({ name: 'Go jobs', filter, cadence: 'daily' }).subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/job-alerts');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ name: 'Go jobs', filter, cadence: 'daily' });
    req.flush(alert);

    expect(result?.id).toBe('alert-1');
  });

  it('updateAlert sends PUT /api/job-alerts/:id', () => {
    let result: JobAlert | undefined;
    service.updateAlert('alert-1', { enabled: false }).subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/job-alerts/alert-1');
    expect(req.request.method).toBe('PUT');
    expect(req.request.body).toEqual({ enabled: false });
    req.flush({ ...alert, enabled: false });

    expect(result?.enabled).toBeFalse();
  });

  it('deleteAlert sends DELETE /api/job-alerts/:id', () => {
    let result: { message: string } | undefined;
    service.deleteAlert('alert-1').subscribe((value) => (result = value));

    const req = httpMock.expectOne('/api/job-alerts/alert-1');
    expect(req.request.method).toBe('DELETE');
    req.flush({ message: 'deleted' });

    expect(result?.message).toBe('deleted');
  });
});
