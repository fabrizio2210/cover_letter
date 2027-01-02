import { Component } from '@angular/core';
import { RouterLink, RouterLinkActive } from '@angular/router';

@Component({
  selector: 'app-admin-nav',
  standalone: true,
  imports: [RouterLink, RouterLinkActive],
  template: `
    <nav class="admin-nav" aria-label="Admin navigation">
      <a routerLink="/admin/dashboard" routerLinkActive="active">Dashboard</a>
      <a routerLink="/admin/settings" routerLinkActive="active">Settings</a>
    </nav>
  `,
  styles: [
    `
      .admin-nav {
        display: flex;
        gap: 0.5rem;
        margin-bottom: 1.25rem;
        padding-bottom: 0.75rem;
        border-bottom: 1px solid rgba(148, 163, 184, 0.25);
      }
      .admin-nav a {
        color: inherit;
        text-decoration: none;
        padding: 0.45rem 0.8rem;
        border-radius: 0.45rem;
        font-weight: 600;
      }
      .admin-nav a.active {
        background: rgba(59, 130, 246, 0.16);
        color: #93c5fd;
      }
    `,
  ],
})
export class AdminNavComponent {}
