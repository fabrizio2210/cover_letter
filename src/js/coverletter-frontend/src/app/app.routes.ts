import { Routes } from '@angular/router';
import { LoginComponent } from './features/auth/login.component';
import { LoginVerifyComponent } from './features/auth/login-verify.component';
import { AdminLoginComponent } from './features/auth/admin-login.component';
import { DashboardComponent } from './features/dashboard/dashboard.component';
import { DashboardOverviewComponent } from './features/dashboard/dashboard-overview.component';
import { JobDiscoveryComponent } from './features/job-discovery/job-discovery.component';
import { IdentitiesComponent } from './features/identities/identities.component';
import { SettingsComponent } from './features/settings/settings.component';
import { AdminSettingsComponent } from './features/settings/admin-settings.component';
import { AdminDashboardComponent } from './features/admin/admin-dashboard.component';
import { authGuard } from './core/auth/auth.guard';
import { adminGuard } from './core/auth/admin.guard';

export const routes: Routes = [
    { path: 'login/verify', component: LoginVerifyComponent },
    { path: 'login', component: LoginComponent },
    { path: 'admin/login', component: AdminLoginComponent },
    { path: 'admin', redirectTo: '/admin/dashboard', pathMatch: 'full' },
    { path: 'admin/dashboard', component: AdminDashboardComponent, canActivate: [adminGuard] },
    { path: 'admin/settings', component: AdminSettingsComponent, canActivate: [adminGuard] },
    { path: 'settings', redirectTo: '/dashboard/settings', pathMatch: 'full' },
    { path: 'job-discovery', redirectTo: '/dashboard/job-discovery', pathMatch: 'full' },
    { path: 'identities', redirectTo: '/dashboard/identities', pathMatch: 'full' },

    // Dashboard acts as a shell with sidebar nav and router-outlet for child pages
    {
        path: 'dashboard',
        component: DashboardComponent,
        canActivate: [authGuard],
        children: [
            { path: '', component: DashboardOverviewComponent }, // Overview page with stats & opportunities
            { path: 'job-discovery', component: JobDiscoveryComponent },
            { path: 'identities', component: IdentitiesComponent },
            { path: 'settings', component: SettingsComponent }
        ]
    },

    // Keep top-level redirect to the login page by default
    { path: '', redirectTo: '/login', pathMatch: 'full' },
    { path: '**', redirectTo: '/dashboard' }
];
