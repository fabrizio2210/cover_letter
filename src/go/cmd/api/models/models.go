package models

import common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"

// Models are generated from proto for consistency. Use proto types.
type Company = common.Company
type Identity = common.Identity
type Job = common.Job
type JobPreferenceScore = common.JobPreferenceScore
type IdentityPreference = common.IdentityPreference
type CrawlTriggerRequest = common.CrawlTriggerRequest
type CrawlTriggerQueuePayload = common.CrawlTriggerQueuePayload
type CrawlProgress = common.CrawlProgress
type ScoringProgress = common.ScoringProgress
type JobUpdateEvent = common.JobUpdateEvent
type UserSettings = common.UserSettings
type UpdateUserSettingsEmailRequest = common.UpdateUserSettingsEmailRequest
type VerifyEmailCodeRequest = common.VerifyEmailCodeRequest
type EmailVerificationCodeResponse = common.EmailVerificationCodeResponse
type AuthConfigResponse = common.AuthConfigResponse
type AuthOTPRequest = common.AuthOTPRequest
type AuthOTPRequestResponse = common.AuthOTPRequestResponse
type AuthOTPVerifyCodeRequest = common.AuthOTPVerifyCodeRequest
type AuthOTPVerifyLinkRequest = common.AuthOTPVerifyLinkRequest
type PasswordLoginRequest = common.PasswordLoginRequest
type AuthTokenResponse = common.AuthTokenResponse
type JobAlertFilter = common.JobAlertFilter
type JobAlert = common.JobAlert
type JobAlertTrackedJob = common.JobAlertTrackedJob
type JobAlertSnapshot = common.JobAlertSnapshot
type CreateJobAlertRequest = common.CreateJobAlertRequest
type UpdateJobAlertRequest = common.UpdateJobAlertRequest
type UpdateCrawlerSchedulerSettingsRequest = common.UpdateCrawlerSchedulerSettingsRequest
type CrawlerSchedulerTickSummary = common.CrawlerSchedulerTickSummary
type CrawlerSchedulerStatusResponse = common.CrawlerSchedulerStatusResponse
