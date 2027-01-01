import { CommonModule } from '@angular/common';
import { Component, EventEmitter, HostListener, Input, OnChanges, OnInit, Output, SimpleChanges, inject } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { RouterLink } from '@angular/router';

import { FeedbackService } from '../../core/services/feedback.service';
import { JobAlertsService } from '../../core/services/job-alerts.service';
import { UserSettingsService } from '../../core/services/user-settings.service';
import {
  CreateJobAlertRequest,
  Identity,
  JobAlert,
  JobAlertFilter,
  ScoredJobDescription,
  Timestamp,
  UpdateJobAlertRequest,
  UserSettings,
} from '../../shared/models/models';

@Component({
  selector: 'app-job-discovery-alerts',
  standalone: true,
  imports: [CommonModule, FormsModule, RouterLink],
  templateUrl: './job-discovery-alerts.component.html',
  styleUrls: ['./job-discovery-alerts.component.css'],
})
export class JobDiscoveryAlertsComponent implements OnInit, OnChanges {
  private jobAlertsService = inject(JobAlertsService);
  private userSettingsService = inject(UserSettingsService);
  private feedbackService = inject(FeedbackService);

  @Input() activeFilter: JobAlertFilter = {
    identity_id: '',
    company_id: '',
    search: '',
    score_threshold: 0,
    min_preferences_met: 0,
    remote_only: false,
    hide_closed: false,
  };
  @Input() identities: Identity[] = [];
  @Input() jobs: ScoredJobDescription[] = [];
  @Input() selectedCompanyId = '';
  @Input() selectedCompanyName = '';
  @Output() filterApplied = new EventEmitter<JobAlertFilter>();

  jobAlerts: JobAlert[] = [];
  alertSettings: UserSettings | null = null;
  alertSettingsLoading = false;
  alertSettingsError = '';
  alertDrawerNotice = '';
  alertModalOpen = false;
  alertEditingId: string | null = null;
  alertFormName = '';
  alertFormCadence: 'daily' | 'weekly' = 'daily';
  alertReplaceFilter = false;
  alertSaving = false;
  manageAlertsOpen = false;
  alertActionId = '';
  alertsHintVisible = false;
  private alertsHintSettingsLoaded = false;

  ngOnInit(): void {
    this.loadJobAlerts();
  }

  ngOnChanges(changes: SimpleChanges): void {
    if (changes['identities']) {
      this.showAlertsHintIfEligible();
    }
  }

  get showAlertsHint(): boolean {
    return this.alertsHintVisible && !this.alertModalOpen && !this.manageAlertsOpen;
  }

  get editingAlert(): JobAlert | null {
    if (!this.alertEditingId) {
      return null;
    }
    return this.jobAlerts.find((alert) => alert.id === this.alertEditingId) || null;
  }

  get alertModalFilter(): JobAlertFilter {
    const editing = this.editingAlert;
    if (this.alertEditingId && editing && !this.alertReplaceFilter) {
      return this.normalizeAlertFilter(editing.filter);
    }
    return this.activeFilter;
  }

  get alertModalFilterChips(): string[] {
    return this.describeAlertFilter(this.alertModalFilter);
  }

  get alertFilterWouldReplace(): boolean {
    const editing = this.editingAlert;
    if (!this.alertEditingId || !this.alertReplaceFilter || !editing) {
      return false;
    }
    return !this.areAlertFiltersEqual(this.activeFilter, editing.filter);
  }

  get alertEmailVerified(): boolean {
    return !!(this.alertSettings?.email_verified && this.alertSettings?.email?.trim());
  }

  get canSaveAlert(): boolean {
    if (this.alertSaving || !this.alertFormName.trim()) {
      return false;
    }
    if (!this.alertEditingId) {
      return !this.alertSettingsLoading && this.alertSettingsError === '' && this.alertEmailVerified;
    }
    return true;
  }

  dismissAlertsHint(): void {
    this.alertsHintVisible = false;
    this.markAlertsHintSeen();
  }

  createAlertFromHint(): void {
    this.openCreateAlertModal();
  }

  @HostListener('document:keydown.escape')
  onEscapeKey(): void {
    if (this.showAlertsHint) {
      this.dismissAlertsHint();
    }
  }

  private showAlertsHintIfEligible(): void {
    if (this.alertsHintVisible || !this.identities || this.identities.length === 0 || this.hasSeenAlertsHint()) {
      return;
    }
    this.alertsHintVisible = true;
    if (!this.alertsHintSettingsLoaded) {
      this.alertsHintSettingsLoaded = true;
      this.refreshAlertSettings();
    }
  }

  private hasSeenAlertsHint(): boolean {
    try {
      return localStorage.getItem(this.alertsHintStorageKey()) === 'true';
    } catch {
      return false;
    }
  }

  private markAlertsHintSeen(): void {
    try {
      localStorage.setItem(this.alertsHintStorageKey(), 'true');
    } catch {
      // Ignore storage errors and keep in-memory dismissal.
    }
  }

  private alertsHintStorageKey(): string {
    return `onboarding.alertsHintSeen:${this.userScope()}`;
  }

  private userScope(): string {
    try {
      const token = localStorage.getItem('token');
      const payloadPart = token?.split('.')[1];
      if (!payloadPart) {
        return 'default';
      }
      const base64 = payloadPart.replace(/-/g, '+').replace(/_/g, '/');
      const padded = base64.padEnd(base64.length + (4 - (base64.length % 4)) % 4, '=');
      const payload = JSON.parse(atob(padded)) as { sub?: unknown };
      return typeof payload.sub === 'string' && payload.sub.trim() ? payload.sub.trim() : 'default';
    } catch {
      return 'default';
    }
  }

  loadJobAlerts(): void {
    this.jobAlertsService.listAlerts().subscribe({
      next: (alerts) => {
        this.jobAlerts = alerts || [];
      },
      error: (error) => {
        console.error('Failed to load job alerts', error);
      },
    });
  }

  refreshAlertSettings(): void {
    this.alertSettingsLoading = true;
    this.alertSettingsError = '';
    this.userSettingsService.getSettings().subscribe({
      next: (settings) => {
        this.alertSettings = settings;
        this.alertSettingsLoading = false;
      },
      error: () => {
        this.alertSettings = null;
        this.alertSettingsLoading = false;
        this.alertSettingsError = 'Unable to check your email verification status.';
      },
    });
  }

  openCreateAlertModal(): void {
    this.dismissAlertsHint();
    this.alertEditingId = null;
    this.alertFormName = this.suggestAlertName(this.activeFilter);
    this.alertFormCadence = 'daily';
    this.alertReplaceFilter = false;
    this.alertModalOpen = true;
    this.refreshAlertSettings();
  }

  openEditAlertModal(alert: JobAlert): void {
    this.alertEditingId = alert.id;
    this.alertFormName = alert.name;
    this.alertFormCadence = alert.cadence === 'weekly' ? 'weekly' : 'daily';
    this.alertReplaceFilter = false;
    this.alertModalOpen = true;
    this.manageAlertsOpen = false;
    this.refreshAlertSettings();
  }

  closeAlertModal(): void {
    if (this.alertSaving) {
      return;
    }
    this.alertModalOpen = false;
    this.alertEditingId = null;
    this.alertReplaceFilter = false;
  }

  openManageAlerts(): void {
    this.dismissAlertsHint();
    this.alertDrawerNotice = '';
    this.manageAlertsOpen = true;
    this.loadJobAlerts();
  }

  closeManageAlerts(): void {
    this.manageAlertsOpen = false;
  }

  saveAlert(): void {
    if (!this.canSaveAlert) {
      return;
    }
    const name = this.alertFormName.trim();
    const cadence = this.alertFormCadence;
    this.alertSaving = true;

    if (this.alertEditingId) {
      const editing = this.editingAlert;
      const payload: UpdateJobAlertRequest = { name, cadence };
      if (
        this.alertReplaceFilter &&
        editing &&
        !this.areAlertFiltersEqual(this.activeFilter, editing.filter)
      ) {
        payload.filter = { ...this.activeFilter };
      }
      this.jobAlertsService.updateAlert(this.alertEditingId, payload).subscribe({
        next: (updated) => {
          this.alertSaving = false;
          this.replaceAlert(updated);
          this.closeAlertModal();
          this.feedbackService.showFeedback(`Updated alert "${updated.name}".`);
          this.loadJobAlerts();
        },
        error: (error) => {
          this.alertSaving = false;
          if (error?.status === 409) {
            this.refreshAlertSettings();
          }
          this.feedbackService.showFeedback(error?.error?.error || 'Failed to update job alert.', true);
        },
      });
      return;
    }

    const payload: CreateJobAlertRequest = {
      name,
      cadence,
      filter: { ...this.activeFilter },
    };
    this.jobAlertsService.createAlert(payload).subscribe({
      next: (created) => {
        this.alertSaving = false;
        this.replaceAlert(created);
        this.closeAlertModal();
        this.feedbackService.showFeedback(`Created alert "${created.name}".`);
        this.loadJobAlerts();
      },
      error: (error) => {
        this.alertSaving = false;
        if (error?.status === 409) {
          this.refreshAlertSettings();
        }
        this.feedbackService.showFeedback(error?.error?.error || 'Failed to create job alert.', true);
      },
    });
  }

  toggleAlertEnabled(alert: JobAlert): void {
    this.alertActionId = alert.id;
    this.alertDrawerNotice = '';
    this.jobAlertsService.updateAlert(alert.id, { enabled: !alert.enabled }).subscribe({
      next: (updated) => {
        this.alertActionId = '';
        this.replaceAlert(updated);
        this.feedbackService.showFeedback(
          `${updated.enabled ? 'Resumed' : 'Paused'} alert "${updated.name}".`,
        );
      },
      error: (error) => {
        this.alertActionId = '';
        if (error?.status === 409) {
          this.alertDrawerNotice = 'Verify your email in Settings before resuming job alerts.';
          this.refreshAlertSettings();
        }
        this.feedbackService.showFeedback(error?.error?.error || 'Failed to update job alert.', true);
      },
    });
  }

  deleteAlert(alert: JobAlert): void {
    if (typeof window !== 'undefined' && !window.confirm(`Delete job alert "${alert.name}"?`)) {
      return;
    }
    this.alertActionId = alert.id;
    this.alertDrawerNotice = '';
    this.jobAlertsService.deleteAlert(alert.id).subscribe({
      next: () => {
        this.alertActionId = '';
        this.jobAlerts = this.jobAlerts.filter((candidate) => candidate.id !== alert.id);
        this.feedbackService.showFeedback(`Deleted alert "${alert.name}".`);
      },
      error: (error) => {
        this.alertActionId = '';
        this.feedbackService.showFeedback(error?.error?.error || 'Failed to delete job alert.', true);
      },
    });
  }

  applyAlertFilter(alert: JobAlert): void {
    const filter = this.normalizeAlertFilter(alert.filter);
    this.manageAlertsOpen = false;
    this.filterApplied.emit(filter);
  }

  formatAlertTimestamp(value?: string | Timestamp | null): string {
    if (!value) {
      return 'Never';
    }
    let date: Date;
    if (typeof value === 'string') {
      date = new Date(value);
    } else {
      date = new Date((value.seconds || 0) * 1000);
    }
    return Number.isNaN(date.getTime()) ? 'Never' : date.toLocaleString();
  }

  trackAlertById(_index: number, alert: JobAlert): string {
    return alert.id;
  }

  describeAlertFilter(filter: JobAlertFilter): string[] {
    const normalized = this.normalizeAlertFilter(filter);
    const chips: string[] = [];
    if (normalized.identity_id) {
      const identity = this.identities.find((candidate) => candidate.id === normalized.identity_id);
      chips.push(
        `Identity: ${identity?.identity || identity?.name || normalized.identity_id.slice(0, 8)}`,
      );
    }
    if (normalized.company_id) {
      chips.push(`Company: ${this.alertCompanyLabel(normalized.company_id)}`);
    }
    if (normalized.search) {
      chips.push(`Search: "${normalized.search}"`);
    }
    if (normalized.score_threshold > 0) {
      chips.push(`Score >= ${normalized.score_threshold}`);
    }
    if (normalized.min_preferences_met > 0) {
      chips.push(`>= ${normalized.min_preferences_met} prefs`);
    }
    if (normalized.remote_only) {
      chips.push('Remote only');
    }
    if (normalized.hide_closed) {
      chips.push('Hide closed');
    }
    return chips.length > 0 ? chips : ['All jobs'];
  }

  private suggestAlertName(filter: JobAlertFilter): string {
    const parts: string[] = [];
    if (filter.identity_id) {
      const identity = this.identities.find((candidate) => candidate.id === filter.identity_id);
      parts.push(identity?.identity || identity?.name || 'Identity');
    }
    if (filter.company_id) {
      parts.push(this.alertCompanyLabel(filter.company_id));
    }
    if (filter.search) {
      parts.push(`"${filter.search}"`);
    }
    return parts.length > 0 ? `${parts.join(' · ')} jobs` : 'All jobs';
  }

  private alertCompanyLabel(companyId: string): string {
    if (companyId === this.selectedCompanyId && this.selectedCompanyName) {
      return this.selectedCompanyName;
    }
    const matchingJob = this.jobs.find((job) => this.getJobCompanyId(job) === companyId);
    return (
      matchingJob?.company_info?.name ||
      matchingJob?.company_name ||
      `Company ${companyId.slice(0, 8)}`
    );
  }

  private getJobCompanyId(job: ScoredJobDescription): string {
    return job.company_info?.id || job.company_id || '';
  }

  private normalizeAlertFilter(filter?: Partial<JobAlertFilter> | null): JobAlertFilter {
    return {
      identity_id: (filter?.identity_id || '').trim(),
      company_id: (filter?.company_id || '').trim(),
      search: (filter?.search || '').trim(),
      score_threshold: Number(filter?.score_threshold) || 0,
      min_preferences_met: Math.max(0, Number(filter?.min_preferences_met) || 0),
      remote_only: !!filter?.remote_only,
      hide_closed: !!filter?.hide_closed,
    };
  }

  private areAlertFiltersEqual(
    left?: Partial<JobAlertFilter> | null,
    right?: Partial<JobAlertFilter> | null,
  ): boolean {
    return (
      JSON.stringify(this.normalizeAlertFilter(left)) ===
      JSON.stringify(this.normalizeAlertFilter(right))
    );
  }

  private replaceAlert(updated: JobAlert): void {
    const index = this.jobAlerts.findIndex((alert) => alert.id === updated.id);
    if (index >= 0) {
      this.jobAlerts[index] = updated;
    } else {
      this.jobAlerts = [updated, ...this.jobAlerts];
    }
  }
}
