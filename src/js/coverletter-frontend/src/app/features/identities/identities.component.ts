import { Component, OnInit, inject } from '@angular/core';
import { CommonModule } from '@angular/common';
import { FormsModule } from '@angular/forms';
import { HttpClient, HttpErrorResponse } from '@angular/common/http';
import { lastValueFrom } from 'rxjs';
import { FeedbackService } from '../../core/services/feedback.service';
import { Identity, IdentityPreference } from '../../shared/models/models';

const IDENTITY_ICONS = ['terminal', 'layers', 'brush', 'favorite', 'psychology', 'engineering', 'code', 'category'];
const ICON_COLORS = [
  { bg: '#dbe3ff', text: '#0053db' },
  { bg: '#e8def8', text: '#6a50a7' },
  { bg: '#d8f2dd', text: '#1a6831' },
  { bg: '#ffddb3', text: '#8b4000' },
];

export interface QuickAddPreferenceOption {
  id: string;
  label: string;
  key: string;
  guidance: string;
  weight: number;
}

const QUICK_ADD_PREFERENCES: QuickAddPreferenceOption[] = [
  {
    id: 'remote-work',
    label: 'Remote work',
    key: 'remote_work',
    guidance: 'Remote or flexible working arrangements',
    weight: 4,
  },
  {
    id: 'tech-stack',
    label: 'Tech stack',
    key: 'tech_stack',
    guidance: 'Tech stack and tools I enjoy working with',
    weight: 4,
  },
  {
    id: 'salary-stage',
    label: 'Salary / Company stage',
    key: 'salary_company_stage',
    guidance: 'Salary expectations and company stage fit',
    weight: 3,
  },
];

@Component({
  selector: 'app-identities',
  standalone: true,
  imports: [CommonModule, FormsModule],
  templateUrl: './identities.component.html',
  styleUrls: ['./identities.component.css'],
})
export class IdentitiesComponent implements OnInit {
  private http = inject(HttpClient);
  private feedbackService = inject(FeedbackService);

  identities: Identity[] = [];
  loading = false;
  savingScheduledCrawlIds = new Set<string>();

  // Per-card edit state
  editCardIndex: number | null = null;
  editName = '';
  editDescription = '';
  editRoles: string[] = [];
  editPreferences: IdentityPreference[] = [];

  // Create modal state
  showCreateModal = false;
  newName = '';
  newDescription = '';
  newRolesInput = '';
  readonly quickAddPreferenceOptions = QUICK_ADD_PREFERENCES;
  selectedQuickAddIds = new Set<string>();
  quickAddWeights: Record<string, number> = {};

  readonly dotRange = [1, 2, 3, 4, 5];

  ngOnInit(): void {
    this.loading = true;
    this.http.get<Identity[]>('/api/identities').subscribe({
      next: (identities) => { this.identities = identities || []; },
      error: (err) => this.showFeedback('Failed to load Job Profiles.', true, err),
    }).add(() => { this.loading = false; });
  }

  // ─── Card meta helpers ──────────────────────────────────────────────────────

  getIdentityIcon(i: number): string {
    return IDENTITY_ICONS[i % IDENTITY_ICONS.length];
  }

  getIconBg(i: number): string {
    return ICON_COLORS[i % ICON_COLORS.length].bg;
  }

  getIconColor(i: number): string {
    return ICON_COLORS[i % ICON_COLORS.length].text;
  }

  displayName(identity: Identity): string {
    return (identity.name || identity.identity || 'Job Profile').trim();
  }

  normalizeRoles(roles?: string[]): string[] {
    return (roles || []).map(r => r.trim()).filter(r => r.length > 0);
  }

  scheduledCrawlEnabled(identity: Identity): boolean {
    return identity.scheduled_crawl_enabled !== false;
  }

  isSavingScheduledCrawl(identity: Identity): boolean {
    return this.savingScheduledCrawlIds.has(identity.id);
  }

  toggleScheduledCrawl(identity: Identity, enabled: boolean): void {
    if (this.isSavingScheduledCrawl(identity)) {
      return;
    }
    const previous = this.scheduledCrawlEnabled(identity);
    this.savingScheduledCrawlIds.add(identity.id);
    this.http.put(`/api/identities/${identity.id}/scheduled-crawl`, {
      scheduled_crawl_enabled: enabled,
    }).subscribe({
      next: () => {
        identity.scheduled_crawl_enabled = enabled;
        this.savingScheduledCrawlIds.delete(identity.id);
        this.showFeedback(
          enabled
            ? 'Automatic job search enabled for this profile.'
            : 'Automatic job search disabled for this profile.'
        );
      },
      error: (err) => {
        identity.scheduled_crawl_enabled = previous;
        this.savingScheduledCrawlIds.delete(identity.id);
        this.showFeedback('Failed to update automatic job search setting.', true, err);
      },
    });
  }

  // ─── Job Profile CRUD ───────────────────────────────────────────────────────

  openCreateModal(): void {
    this.newName = '';
    this.newDescription = '';
    this.newRolesInput = '';
    this.selectedQuickAddIds = new Set<string>();
    this.quickAddWeights = {};
    this.showCreateModal = true;
  }

  closeCreateModal(): void {
    this.showCreateModal = false;
  }

  slugifyProfileName(name: string): string {
    return (name || '')
      .normalize('NFKD')
      .replace(/[\u0300-\u036f]/g, '')
      .toLowerCase()
      .trim()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '');
  }

  toggleQuickAddPreference(optionId: string): void {
    if (this.selectedQuickAddIds.has(optionId)) {
      this.selectedQuickAddIds.delete(optionId);
      return;
    }
    this.selectedQuickAddIds.add(optionId);
  }

  isQuickAddPreferenceSelected(optionId: string): boolean {
    return this.selectedQuickAddIds.has(optionId);
  }

  get selectedQuickAddOptions(): QuickAddPreferenceOption[] {
    return this.quickAddPreferenceOptions.filter((option) =>
      this.isQuickAddPreferenceSelected(option.id)
    );
  }

  get selectedQuickAddPreferences(): IdentityPreference[] {
    return this.selectedQuickAddOptions.map((option) => ({
      key: option.key,
      guidance: option.guidance,
      weight: this.getQuickAddWeight(option),
      enabled: true,
    }));
  }

  getQuickAddWeight(option: QuickAddPreferenceOption): number {
    return this.quickAddWeights[option.id] ?? option.weight;
  }

  setQuickAddWeight(optionId: string, weight: number): void {
    const normalized = Math.max(1, Math.min(5, Math.round(weight)));
    this.quickAddWeights[optionId] = normalized;
  }

  createIdentity(): void {
    const profileName = this.newName.trim();
    if (!profileName) {
      this.showFeedback('Profile name is required.', true);
      return;
    }

    const slug = this.slugifyProfileName(profileName);
    if (!slug) {
      this.showFeedback('Please enter a valid profile name.', true);
      return;
    }

    const roles = this.parseRolesInput(this.newRolesInput);
    const payload: Record<string, unknown> = {
      identity: slug,
      name: profileName,
    };
    if (this.newDescription.trim()) payload['description'] = this.newDescription.trim();
    if (roles.length > 0) payload['roles'] = roles;

    const quickPreferences = this.selectedQuickAddPreferences;

    this.http.post<Identity>('/api/identities', payload).subscribe({
      next: (created) => {
        const createdId = created?.id || (created as (Identity & { _id?: string }) | null)?._id;
        if (quickPreferences.length > 0 && createdId) {
          this.http.put(`/api/identities/${createdId}/preferences`, {
            preferences: quickPreferences,
          }).subscribe({
            next: () => this.finishCreateProfile(),
            error: (err) => {
              this.showFeedback('Job Profile created, but preferences could not be saved.', true, err);
              this.closeCreateModal();
              this.reloadIdentities();
            },
          });
          return;
        }
        this.finishCreateProfile();
      },
      error: (err) => this.showFeedback('Failed to create Job Profile.', true, err),
    });
  }

  confirmDelete(identity: Identity): void {
    if (window.confirm(`Delete Job Profile "${this.displayName(identity)}"?`)) {
      this.http.delete(`/api/identities/${identity.id}`).subscribe({
        next: () => { this.showFeedback('Job Profile deleted.'); this.reloadIdentities(); },
        error: (err) => this.showFeedback('Failed to delete Job Profile.', true, err),
      });
    }
  }

  // ─── Card edit mode ─────────────────────────────────────────────────────────

  startEdit(i: number): void {
    this.editCardIndex = i;
    const id = this.identities[i];
    this.editName = id.name || '';
    this.editDescription = id.description || '';
    this.editRoles = this.normalizeRoles(id.roles);
    if (this.editRoles.length === 0) this.editRoles = [''];
    this.editPreferences = (id.preferences || []).map(p => ({ ...p }));
  }

  cancelEdit(): void {
    this.editCardIndex = null;
  }

  async saveEdit(identity: Identity): Promise<void> {
    const ops: Promise<unknown>[] = [];

    if (this.editName.trim() !== (identity.name || '').trim()) {
      ops.push(lastValueFrom(this.http.put(`/api/identities/${identity.id}/name`, { name: this.editName.trim() })));
    }
    if (this.editDescription.trim() !== (identity.description || '').trim()) {
      ops.push(lastValueFrom(this.http.put(`/api/identities/${identity.id}/description`, { description: this.editDescription.trim() })));
    }

    const nextRoles = this.normalizeRoles(this.editRoles);
    const currentRoles = this.normalizeRoles(identity.roles);
    if (!this.sameRoles(nextRoles, currentRoles)) {
      ops.push(lastValueFrom(this.http.put(`/api/identities/${identity.id}/roles`, { roles: nextRoles })));
    }

    const nextPrefs = this.editPreferences.filter(p => p.key.trim());
    const currentPrefsJson = JSON.stringify(identity.preferences || []);
    const nextPrefsJson = JSON.stringify(nextPrefs);
    if (nextPrefsJson !== currentPrefsJson) {
      ops.push(lastValueFrom(this.http.put(`/api/identities/${identity.id}/preferences`, { preferences: nextPrefs })));
    }

    if (ops.length === 0) {
      this.showFeedback('No changes detected.');
      this.cancelEdit();
      return;
    }

    try {
      await Promise.all(ops);
      this.showFeedback('Job Profile updated.');
      this.cancelEdit();
      this.reloadIdentities();
    } catch (err) {
      this.showFeedback('Failed to update Job Profile.', true, err as HttpErrorResponse);
    }
  }

  // ─── Role editing ────────────────────────────────────────────────────────────

  addRole(): void {
    this.editRoles.push('');
  }

  removeRole(index: number): void {
    this.editRoles.splice(index, 1);
    if (this.editRoles.length === 0) this.editRoles.push('');
  }

  trackByIndex(index: number): number {
    return index;
  }

  // ─── Preference editing ──────────────────────────────────────────────────────

  addPreference(): void {
    this.editPreferences.push({ key: '', guidance: '', weight: 3, enabled: true });
  }

  removePreference(index: number): void {
    this.editPreferences.splice(index, 1);
  }

  setPrefWeight(prefIndex: number, weight: number): void {
    this.editPreferences[prefIndex].weight = weight;
  }

  // ─── Private helpers ─────────────────────────────────────────────────────────

  private finishCreateProfile(): void {
    this.showFeedback('Job Profile created.');
    this.closeCreateModal();
    this.reloadIdentities();
  }

  private reloadIdentities(): void {
    this.http.get<Identity[]>('/api/identities').subscribe({
      next: (data) => { this.identities = data || []; },
      error: (err) => this.showFeedback('Failed to reload Job Profiles.', true, err),
    });
  }

  private parseRolesInput(input: string): string[] {
    return input.split(',').map(r => r.trim()).filter(r => r.length > 0);
  }

  private sameRoles(a: string[], b: string[]): boolean {
    return a.length === b.length && a.every((v, i) => v === b[i]);
  }

  private showFeedback(message: string, isError = false, error?: unknown): void {
    if (error) console.error(error);
    this.feedbackService.showFeedback(message, isError);
  }
}
