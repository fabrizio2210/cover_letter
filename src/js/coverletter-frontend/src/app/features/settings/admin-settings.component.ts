import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { HttpErrorResponse } from '@angular/common/http';
import { FeedbackService } from '../../core/services/feedback.service';
import { AdminSchedulerService } from '../../core/services/admin-scheduler.service';
import { CrawlerSchedulerStatus, Timestamp } from '../../shared/models/models';

@Component({
  selector: 'app-admin-settings',
  standalone: true,
  imports: [CommonModule],
  templateUrl: './admin-settings.component.html',
  styleUrls: ['./admin-settings.component.css'],
})
export class AdminSettingsComponent implements OnInit {
  private readonly schedulerService = inject(AdminSchedulerService);
  private readonly feedbackService = inject(FeedbackService);

  status: CrawlerSchedulerStatus | null = null;
  loading = true;
  loadFailed = false;
  saving = false;

  ngOnInit(): void {
    this.loadStatus();
  }

  loadStatus(): void {
    this.loading = true;
    this.loadFailed = false;
    this.schedulerService.getStatus().subscribe({
      next: (status) => {
        this.status = status;
        this.loading = false;
      },
      error: () => {
        this.loadFailed = true;
        this.loading = false;
      },
    });
  }

  toggleEnabled(enabled: boolean): void {
    if (this.saving) {
      return;
    }
    this.saving = true;
    this.schedulerService.setEnabled(enabled).subscribe({
      next: (status) => {
        this.status = status;
        this.saving = false;
        this.feedbackService.showFeedback(
          status.scheduled_crawl_enabled ? 'Scheduled crawling enabled.' : 'Scheduled crawling disabled.'
        );
      },
      error: (err: HttpErrorResponse) => {
        this.saving = false;
        const message = err?.error?.error || 'Failed to update scheduler settings.';
        this.feedbackService.showFeedback(message, true);
      },
    });
  }

  statusLabel(): string {
    if (!this.status) {
      return '';
    }
    if (!this.status.scheduler_online) {
      return 'Scheduler offline';
    }
    if (this.status.env_override_active) {
      return 'Overridden by environment';
    }
    return this.status.effective_enabled ? 'Enabled' : 'Disabled';
  }

  statusClass(): string {
    if (!this.status || !this.status.scheduler_online) {
      return 'offline';
    }
    if (this.status.env_override_active) {
      return 'overridden';
    }
    return this.status.effective_enabled ? 'enabled' : 'disabled';
  }

  formatTimestamp(value: Timestamp | null | undefined): string {
    if (!value) {
      return '—';
    }
    const date = new Date((value.seconds || 0) * 1000 + Math.floor((value.nanos || 0) / 1_000_000));
    return Number.isNaN(date.getTime()) ? '—' : date.toISOString().replace('.000Z', 'Z');
  }
}
