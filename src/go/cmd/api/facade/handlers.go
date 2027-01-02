package facade

import (
	alertsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/alerts"
	authdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/auth"
	companiesdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/companies"
	crawlsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/crawls"
	identitiesdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/identities"
	jobsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/jobs"
	settingsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/settings"
)

// Login is implemented in the auth domain slice.
var Login = authdomain.Login

// AdminLogin is the admin-only login endpoint.
var AdminLogin = authdomain.AdminLogin

// LoadRuntimeSecrets validates JWT signing secrets at startup.
var LoadRuntimeSecrets = authdomain.LoadRuntimeSecrets

// NewRedisAuthGuard creates the Redis-backed login and OTP abuse guard.
var NewRedisAuthGuard = authdomain.NewRedisAuthGuard

// AuthConfig reports enabled public login capabilities.
var AuthConfig = authdomain.AuthConfig

// NewOTPHandlers creates the email OTP and magic-link handlers.
var NewOTPHandlers = authdomain.NewOTPHandlers

// NewRedisOTPStore creates the Redis-backed login challenge store.
var NewRedisOTPStore = authdomain.NewRedisOTPStore

var GetIdentities = identitiesdomain.GetIdentities
var CreateIdentity = identitiesdomain.CreateIdentity
var DeleteIdentity = identitiesdomain.DeleteIdentity
var UpdateIdentityDescription = identitiesdomain.UpdateIdentityDescription
var UpdateIdentityName = identitiesdomain.UpdateIdentityName
var UpdateIdentityRoles = identitiesdomain.UpdateIdentityRoles
var UpdateIdentityPreferences = identitiesdomain.UpdateIdentityPreferences
var UpdateIdentityScheduledCrawl = identitiesdomain.UpdateIdentityScheduledCrawl

var GetSettings = settingsdomain.GetSettings
var GetCrawlerSchedulerSettings = settingsdomain.GetCrawlerSchedulerSettings
var UpdateCrawlerSchedulerSettings = settingsdomain.UpdateCrawlerSchedulerSettings
var SetEmail = settingsdomain.SetEmail
var DeleteEmail = settingsdomain.DeleteEmail
var NewRedisVerificationStore = settingsdomain.NewRedisVerificationStore
var NewRedisEmailQueue = settingsdomain.NewRedisEmailQueue
var NewEmailVerificationHandlers = settingsdomain.NewEmailVerificationHandlers

const DefaultEmailQueueName = settingsdomain.DefaultEmailQueueName

var GetCompanies = companiesdomain.GetCompanies
var CreateCompany = companiesdomain.CreateCompany
var UpdateCompany = companiesdomain.UpdateCompany
var DeleteCompany = companiesdomain.DeleteCompany

var GetJobDescriptions = jobsdomain.GetJobDescriptions
var StreamJobUpdates = jobsdomain.StreamJobUpdates
var GetJobDescription = jobsdomain.GetJobDescription
var GetJobPreferenceScores = jobsdomain.GetJobPreferenceScores
var CreateJobDescription = jobsdomain.CreateJobDescription
var UpdateJobDescription = jobsdomain.UpdateJobDescription
var DeleteJobDescription = jobsdomain.DeleteJobDescription
var ScoreJobDescription = jobsdomain.ScoreJobDescription
var CheckJobDescription = jobsdomain.CheckJobDescription

var GetJobAlerts = alertsdomain.ListJobAlerts
var CreateJobAlert = alertsdomain.CreateJobAlert
var UpdateJobAlert = alertsdomain.UpdateJobAlert
var DeleteJobAlert = alertsdomain.DeleteJobAlert

var TriggerCrawl = crawlsdomain.TriggerCrawl
var GetActiveCrawls = crawlsdomain.GetActiveCrawls
var GetLastRunWorkflowStats = crawlsdomain.GetLastRunWorkflowStats
var GetWorkflowCumulativeJobs = crawlsdomain.GetWorkflowCumulativeJobs
var GetActivitySummary = crawlsdomain.GetActivitySummary
var GetAdminActivitySummary = crawlsdomain.GetAdminActivitySummary
var GetAdminLastRunWorkflowStats = crawlsdomain.GetAdminLastRunWorkflowStats
var GetAdminWorkflowCumulativeJobs = crawlsdomain.GetAdminWorkflowCumulativeJobs
var GetAdminHeuristicCareersSummary = crawlsdomain.GetAdminHeuristicCareersSummary
var GetAdminJobDiscoverySummary = crawlsdomain.GetAdminJobDiscoverySummary
var GetAdminWorkflowRuns = crawlsdomain.GetAdminWorkflowRuns
var StreamCrawlProgress = crawlsdomain.StreamCrawlProgress
var GetActiveScoring = crawlsdomain.GetActiveScoring
var StreamScoringProgress = crawlsdomain.StreamScoringProgress
