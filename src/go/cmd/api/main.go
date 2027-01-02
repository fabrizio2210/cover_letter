package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	alertsdomain "github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/alerts"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/domains/identities"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/facade"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"

	"github.com/gin-gonic/gin"
)

func main() {
	secrets, err := facade.LoadRuntimeSecrets()
	if err != nil {
		log.Fatalf("invalid authentication configuration: %v", err)
	}
	jwtSecret := secrets.JWTSecret
	adminJWTSecret := secrets.AdminJWTSecret
	emailQueueName := os.Getenv("EMAILS_TO_SEND_QUEUE")
	if emailQueueName == "" {
		emailQueueName = facade.DefaultEmailQueueName
	}
	redisClient := redisutil.NewClient()
	authGuard := facade.NewRedisAuthGuard(redisClient, jwtSecret)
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
		authGuard,
	)

	identities.SetAlertCleanup(alertsdomain.RemoveAlertsForIdentity)

	r := gin.Default()
	if err := middleware.ConfigureTrustedProxies(r, os.Getenv("TRUSTED_PROXY_CIDRS")); err != nil {
		log.Fatalf("invalid proxy configuration: %v", err)
	}
	r.Use(middleware.RequestID(), middleware.Metrics(), middleware.BodyLimit())

	rateLimiter := middleware.NewRedisAPIRateLimiter(redisClient, middleware.LoadRateLimitConfig(), jwtSecret)
	rateLimit := middleware.APIRateLimit(rateLimiter)

	r.GET("/api/auth/config", rateLimit, facade.AuthConfig)
	r.POST("/api/auth/otp/request", rateLimit, otpHandlers.Request)
	r.POST("/api/auth/otp/verify", rateLimit, otpHandlers.VerifyCode)
	r.POST("/api/auth/otp/verify-link", rateLimit, otpHandlers.VerifyLink)
	r.POST("/api/login", rateLimit, facade.Login(jwtSecret, authGuard))
	r.POST("/api/admin/login", rateLimit, facade.AdminLogin(adminJWTSecret, authGuard))

	admin := r.Group("/api/admin")
	admin.Use(middleware.Admin(adminJWTSecret), rateLimit)
	{
		admin.GET("/settings/scheduler", facade.GetCrawlerSchedulerSettings)
		admin.PUT("/settings/scheduler", facade.UpdateCrawlerSchedulerSettings)
		admin.GET("/crawls/activity-summary", facade.GetAdminActivitySummary)
		admin.GET("/crawls/last-run/workflow-stats", facade.GetAdminLastRunWorkflowStats)
		admin.GET("/crawls/workflow-cumulative-jobs", facade.GetAdminWorkflowCumulativeJobs)
		admin.GET("/crawls/heuristic-careers-summary", facade.GetAdminHeuristicCareersSummary)
		admin.GET("/crawls/job-discovery-summary", facade.GetAdminJobDiscoverySummary)
		admin.GET("/crawls/workflow-runs", facade.GetAdminWorkflowRuns)

		// Global collection mutations are admin-only.
		admin.POST("/companies", facade.CreateCompany)
		admin.PUT("/companies/:id", facade.UpdateCompany)
		admin.DELETE("/companies/:id", facade.DeleteCompany)

		admin.POST("/job-descriptions", facade.CreateJobDescription)
		admin.PUT("/job-descriptions/:id", facade.UpdateJobDescription)
		admin.DELETE("/job-descriptions/:id", facade.DeleteJobDescription)
	}

	auth := r.Group("/api")
	auth.Use(middleware.JWT(jwtSecret), rateLimit)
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

	indexCtx, cancelIndexes := context.WithTimeout(context.Background(), 15*time.Second)
	if err := db.EnsureGlobalIndexes(indexCtx); err != nil {
		log.Printf("warning: failed to ensure global MongoDB indexes: %v", err)
	}
	cancelIndexes()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := serveHTTP(ctx, newHTTPServer(":8080", r)); err != nil {
		log.Fatalf("api server error: %v", err)
	}
}

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 * 1024,
	}
}

func serveHTTP(ctx context.Context, server *http.Server) error {
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()
	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		err := <-serveErr
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
