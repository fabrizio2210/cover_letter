/// <reference types="jasmine" />

import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { of, throwError } from 'rxjs';
import { FeedbackService } from '../../core/services/feedback.service';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import { CrawlerSchedulerStatus } from '../../shared/models/models';
import { AdminSettingsComponent } from './admin-settings.component';

describe('AdminSettingsComponent', () => {
  let fixture: ComponentFixture<AdminSettingsComponent>;
  let component: AdminSettingsComponent;
  let schedulerService: jasmine.SpyObj<AdminSchedulerService>;
  let feedbackService: jasmine.SpyObj<FeedbackService>;

  const baseStatus: CrawlerSchedulerStatus = {
    scheduled_crawl_enabled: true,
    env_enabled: true,
    effective_enabled: true,
    env_override_active: false,
    scheduler_online: true,
    cron: '0 */6 * * *',
    running: false,
    heartbeat_at: { seconds: 100, nanos: 0 },
    next_tick_at: null,
    last_tick_at: null,
    last_tick_summary: null,
    queued_triggers: 2,
    active_runs: 1,
    updated_at: null,
  };

  beforeEach(() => {
    schedulerService = jasmine.createSpyObj('AdminSchedulerService', ['getStatus', 'setEnabled']);
    schedulerService.getStatus.and.returnValue(of(baseStatus));
    schedulerService.setEnabled.and.returnValue(of({ ...baseStatus, scheduled_crawl_enabled: false }));
    feedbackService = jasmine.createSpyObj('FeedbackService', ['showFeedback']);

    TestBed.configureTestingModule({
      imports: [AdminSettingsComponent],
      providers: [
        provideRouter([]),
        { provide: AdminSchedulerService, useValue: schedulerService },
        { provide: FeedbackService, useValue: feedbackService },
      ],
    });
    fixture = TestBed.createComponent(AdminSettingsComponent);
    component = fixture.componentInstance;
  });

  it('loads and renders scheduler configuration', () => {
    fixture.detectChanges();
    const text = fixture.nativeElement.textContent as string;
    expect(schedulerService.getStatus).toHaveBeenCalled();
    expect(text).toContain('Crawler Scheduler');
    expect(text).toContain('Enabled');
    expect(text).toContain('0 */6 * * *');
    expect(text).not.toContain('Global Queue Backlog');
  });

  it('shows environment override and offline states', () => {
    schedulerService.getStatus.and.returnValue(of({
      ...baseStatus,
      env_enabled: false,
      effective_enabled: false,
      env_override_active: true,
    }));
    fixture.detectChanges();
    expect(component.statusLabel()).toBe('Overridden by environment');
    expect(fixture.nativeElement.textContent).toContain('CRAWLER_SCHEDULER_ENABLED=0');

    component.status = { ...baseStatus, scheduler_online: false };
    expect(component.statusLabel()).toBe('Scheduler offline');
  });

  it('shows an error with retry when loading fails', () => {
    schedulerService.getStatus.and.returnValue(throwError(() => new Error('offline')));
    fixture.detectChanges();
    expect(component.loadFailed).toBeTrue();
    expect(fixture.nativeElement.textContent).toContain('Retry');
  });

  it('updates the global toggle from the server response', () => {
    fixture.detectChanges();
    component.toggleEnabled(false);
    expect(schedulerService.setEnabled).toHaveBeenCalledWith(false);
    expect(component.status?.scheduled_crawl_enabled).toBeFalse();
    expect(feedbackService.showFeedback).toHaveBeenCalled();
  });
});
