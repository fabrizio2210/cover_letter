import { Injectable, inject } from '@angular/core';
import { HttpClient } from '@angular/common/http';
import { Observable } from 'rxjs';
import { CrawlerSchedulerStatus } from '../../shared/models/models';

@Injectable({ providedIn: 'root' })
export class AdminSchedulerService {
  private readonly http = inject(HttpClient);

  getStatus(): Observable<CrawlerSchedulerStatus> {
    return this.http.get<CrawlerSchedulerStatus>('/api/admin/settings/scheduler');
  }

  setEnabled(scheduledCrawlEnabled: boolean): Observable<CrawlerSchedulerStatus> {
    return this.http.put<CrawlerSchedulerStatus>('/api/admin/settings/scheduler', {
      scheduled_crawl_enabled: scheduledCrawlEnabled,
    });
  }
}
