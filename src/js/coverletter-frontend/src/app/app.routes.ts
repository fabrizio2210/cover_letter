import { Routes } from '@angular/router';
import { LoginComponent } from './features/auth/login.component';
import { AdminLoginComponent } from './features/auth/admin-login.component';
import { DashboardComponent } from './features/dashboard/dashboard.component';
import { DashboardOverviewComponent } from './features/dashboard/dashboard-overview.component';
import { JobDiscoveryComponent } from './features/job-discovery/job-discovery.component';
import { IdentitiesComponent } from './features/identities/identities.component';
import { SettingsComponent } from './features/settings/settings.component';
import { authGuard } from './core/auth/auth.guard';

export const routes: Routes = [
    { path: 'login', component: LoginComponent },
    { path: 'admin/login', component: AdminLoginComponent },
    { path: 'settings', redirectTo: '/dashboard/settings', pathMatch: 'full' },

    // Dashboard acts as a shell with sidebar nav and router-outlet for child pages
    {
        path: 'dashboard',
        component: DashboardComponent,
        canActivate: [authGuard],
        children: [
            { path: '', component: DashboardOverviewComponent }, // Overview page with stats & opportunities
            { path: 'job-discovery', component: JobDiscoveryComponent },
            { path: 'identities', component: IdentitiesComponent },
            { path: 'settings', component: SettingsComponent },
            { path: 'fields', redirectTo: 'settings', pathMatch: 'full' }
        ]
    },

    // Keep top-level redirect to the login page by default
    { path: '', redirectTo: '/login', pathMatch: 'full' }
];
