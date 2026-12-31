package main

import (
	"os"

	alertsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/alerts"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/identities"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/facade"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"

	"github.com/gin-gonic/gin"
)

var jwtSecret = []byte("change_this_secret") // Should be set via env in production

func main() {
	if envSecret := os.Getenv("JWT_SECRET"); envSecret != "" {
		jwtSecret = []byte(envSecret)
	}

	adminJWTSecret := []byte(os.Getenv("ADMIN_JWT_SECRET"))
	emailQueueName := os.Getenv("EMAILS_TO_SEND_QUEUE")
	if emailQueueName == "" {
		emailQueueName = facade.DefaultEmailQueueName
	}
	redisClient := redisutil.NewClient()
	startAPIObservability(redisClient)
	verificationHandlers := facade.NewEmailVerificationHandlers(
		facade.NewRedisVerificationStore(redisClient),
		facade.NewRedisEmailQueue(redisClient, emailQueueName),
		jwtSecret,
	)
	otpHandlers := facade.NewOTPHandlers(
		facade.NewRedisOTPStore(redisClient),
		facade.NewRedisEmailQueue(redisClient, emailQueueName),
		jwtSecret,
		os.Getenv("AUTH_ALLOWED_EMAILS"),
		os.Getenv("APP_BASE_URL"),
	)

	identities.SetAlertCleanup(alertsdomain.RemoveAlertsForIdentity)

	r := gin.Default()
	r.Use(middleware.RequestID(), middleware.Metrics())

	r.GET("/api/auth/config", facade.AuthConfig)
	r.POST("/api/auth/otp/request", otpHandlers.Request)
	r.POST("/api/auth/otp/verify", otpHandlers.VerifyCode)
	r.POST("/api/auth/otp/verify-link", otpHandlers.VerifyLink)
	r.POST("/api/login", facade.Login(jwtSecret))
	r.POST("/api/admin/login", facade.AdminLogin(adminJWTSecret))

	admin := r.Group("/api/admin")
	admin.Use(middleware.Admin(adminJWTSecret))
	{
		admin.GET("/settings/scheduler", facade.GetCrawlerSchedulerSettings)
		admin.PUT("/settings/scheduler", facade.UpdateCrawlerSchedulerSettings)
		admin.GET("/crawls/activity-summary", facade.GetAdminActivitySummary)
		admin.GET("/crawls/last-run/workflow-stats", facade.GetAdminLastRunWorkflowStats)
		admin.GET("/crawls/workflow-cumulative-jobs", facade.GetAdminWorkflowCumulativeJobs)

		// Global collection mutations are admin-only.
		admin.POST("/companies", facade.CreateCompany)
		admin.PUT("/companies/:id", facade.UpdateCompany)
		admin.DELETE("/companies/:id", facade.DeleteCompany)

		admin.POST("/job-descriptions", facade.CreateJobDescription)
		admin.PUT("/job-descriptions/:id", facade.UpdateJobDescription)
		admin.DELETE("/job-descriptions/:id", facade.DeleteJobDescription)
	}

	auth := r.Group("/api")
	auth.Use(middleware.JWT(jwtSecret))
	{
		auth.GET("/identities", facade.GetIdentities)
		auth.POST("/identities", facade.CreateIdentity)
		auth.DELETE("/identities/:id", facade.DeleteIdentity)
		auth.PUT("/identities/:id/description", facade.UpdateIdentityDescription)
		auth.PUT("/identities/:id/name", facade.UpdateIdentityName)
		auth.PUT("/identities/:id/roles", facade.UpdateIdentityRoles)
		auth.PUT("/identities/:id/preferences", facade.UpdateIdentityPreferences)
		auth.PUT("/identities/:id/scheduled-crawl", facade.UpdateIdentityScheduledCrawl)
		auth.GET("/settings", facade.GetSettings)
		auth.PUT("/settings/email", facade.SetEmail)
		auth.DELETE("/settings/email", facade.DeleteEmail)
		auth.POST("/settings/email/verification-code", verificationHandlers.SendCode)
		auth.POST("/settings/email/verify", verificationHandlers.VerifyCode)

		// Company read endpoint (mutations are admin-only)
		auth.GET("/companies", facade.GetCompanies)

		auth.GET("/job-descriptions", facade.GetJobDescriptions)
		auth.GET("/job-descriptions/stream", facade.StreamJobUpdates)
		auth.GET("/job-descriptions/:id", facade.GetJobDescription)
		auth.GET("/job-preference-scores", facade.GetJobPreferenceScores)
		auth.POST("/job-descriptions/:id/score", facade.ScoreJobDescription)
		auth.POST("/job-descriptions/:id/check", facade.CheckJobDescription)

		auth.GET("/job-alerts", facade.GetJobAlerts)
		auth.POST("/job-alerts", facade.CreateJobAlert)
		auth.PUT("/job-alerts/:id", facade.UpdateJobAlert)
		auth.DELETE("/job-alerts/:id", facade.DeleteJobAlert)

		auth.POST("/crawls", facade.TriggerCrawl)
		auth.GET("/crawls/active", facade.GetActiveCrawls)
		auth.GET("/crawls/activity-summary", facade.GetActivitySummary)
		auth.GET("/crawls/last-run/workflow-stats", facade.GetLastRunWorkflowStats)
		auth.GET("/crawls/workflow-cumulative-jobs", facade.GetWorkflowCumulativeJobs)
		auth.GET("/crawls/stream", facade.StreamCrawlProgress)
		auth.GET("/scoring/active", facade.GetActiveScoring)
		auth.GET("/scoring/stream", facade.StreamScoringProgress)
	}

	r.Run(":8080")
}
