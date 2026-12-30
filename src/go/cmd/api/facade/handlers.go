package facade

import (
	authdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/auth"
	companiesdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/companies"
	crawlsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/crawls"
	fieldsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/fields"
	identitiesdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/identities"
	jobsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/jobs"
	settingsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/settings"
)

// Login is implemented in the auth domain slice.
var Login = authdomain.Login

// AdminLogin is the admin-only login endpoint.
var AdminLogin = authdomain.AdminLogin

var GetIdentities = identitiesdomain.GetIdentities
var CreateIdentity = identitiesdomain.CreateIdentity
var DeleteIdentity = identitiesdomain.DeleteIdentity
var UpdateIdentityDescription = identitiesdomain.UpdateIdentityDescription
var UpdateIdentityName = identitiesdomain.UpdateIdentityName
var UpdateIdentityRoles = identitiesdomain.UpdateIdentityRoles
var UpdateIdentityPreferences = identitiesdomain.UpdateIdentityPreferences
var AssociateFieldWithIdentity = identitiesdomain.AssociateFieldWithIdentity

var GetSettings = settingsdomain.GetSettings
var SetEmail = settingsdomain.SetEmail
var DeleteEmail = settingsdomain.DeleteEmail

var GetFields = fieldsdomain.GetFields
var CreateField = fieldsdomain.CreateField
var UpdateField = fieldsdomain.UpdateField
var DeleteField = fieldsdomain.DeleteField

var GetCompanies = companiesdomain.GetCompanies
var CreateCompany = companiesdomain.CreateCompany
var UpdateCompany = companiesdomain.UpdateCompany
var AssociateFieldWithCompany = companiesdomain.AssociateFieldWithCompany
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

var TriggerCrawl = crawlsdomain.TriggerCrawl
var GetActiveCrawls = crawlsdomain.GetActiveCrawls
var GetLastRunWorkflowStats = crawlsdomain.GetLastRunWorkflowStats
var GetWorkflowCumulativeJobs = crawlsdomain.GetWorkflowCumulativeJobs
var GetActivitySummary = crawlsdomain.GetActivitySummary
var StreamCrawlProgress = crawlsdomain.StreamCrawlProgress
var GetActiveScoring = crawlsdomain.GetActiveScoring
var StreamScoringProgress = crawlsdomain.StreamScoringProgress
