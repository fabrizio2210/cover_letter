package alerts

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/internal/alerttime"
	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	maxAlertsPerUser = 20
	maxAlertNameLen  = 120
)

var getStore = func() Store {
	return NewMongoStore(db.GetDB())
}

var nowFunc = func() time.Time {
	return time.Now().UTC()
}

var newAlertID = func() string {
	return primitive.NewObjectID().Hex()
}

type snapshotBuilder func(ctx context.Context, userID string, filter jobfilter.Filter) ([]*common.JobAlertTrackedJob, error)

var buildSnapshot snapshotBuilder = defaultBuildSnapshot

func authenticatedUserID(c *gin.Context) (string, bool) {
	userIDValue, exists := c.Get("userId")
	userID, ok := userIDValue.(string)
	if !exists || !ok || strings.TrimSpace(userID) == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return "", false
	}
	return userID, true
}

func ListJobAlerts(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}
	store := getStore()
	if err := store.EnsureIndexes(c.Request.Context(), userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to prepare job alerts"})
		return
	}
	alerts, err := store.ListAlerts(c.Request.Context(), userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job alerts"})
		return
	}
	response := make([]gin.H, 0, len(alerts))
	for _, alert := range alerts {
		response = append(response, alertResponse(alert))
	}
	c.JSON(http.StatusOK, response)
}

func CreateJobAlert(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}

	var request common.CreateJobAlertRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	name, validName := normalizeAlertName(request.GetName())
	if !validName {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Alert name is required"})
		return
	}
	if err := alerttime.ValidateCadence(request.GetCadence()); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid cadence"})
		return
	}
	if request.GetFilter() == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Filter is required"})
		return
	}
	filter := jobfilter.FromProto(request.GetFilter())
	if err := filter.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	store := getStore()
	ctx := c.Request.Context()
	if err := store.EnsureIndexes(ctx, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to prepare job alerts"})
		return
	}
	verified, err := store.IsEmailVerified(ctx, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check email verification"})
		return
	}
	if !verified {
		c.JSON(http.StatusConflict, gin.H{"error": "Verify your email before creating job alerts"})
		return
	}
	unlock := lockAlertCreate(userID)
	defer unlock()

	count, err := store.CountAlerts(ctx, userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count job alerts"})
		return
	}
	if count >= maxAlertsPerUser {
		c.JSON(http.StatusConflict, gin.H{"error": "Maximum of 20 job alerts reached"})
		return
	}
	if !checkAlertSnapshotRateLimit(c, userID) {
		return
	}

	trackedJobs, err := buildSnapshot(ctx, userID, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to evaluate job alert filter"})
		return
	}
	hourUTC, weekdayUTC, err := scheduleConfigFromEnv()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Invalid alert schedule configuration"})
		return
	}
	now := nowFunc()
	nextRun, err := alerttime.NextRun(now, request.GetCadence(), hourUTC, weekdayUTC)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to compute alert schedule"})
		return
	}

	nowTimestamp := timestamppb.New(now)
	alert := &common.JobAlert{
		Id:              newAlertID(),
		Name:            name,
		Filter:          filter.ToProto(),
		Cadence:         request.GetCadence(),
		Enabled:         true,
		TrackedJobCount: int32(len(trackedJobs)),
		NextRunAt:       timestamppb.New(nextRun),
		CreatedAt:       nowTimestamp,
		UpdatedAt:       nowTimestamp,
	}
	snapshot := &common.JobAlertSnapshot{
		AlertId:     alert.GetId(),
		TrackedJobs: trackedJobs,
		UpdatedAt:   nowTimestamp,
	}
	if err := store.InsertAlert(ctx, userID, alert, snapshot); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create job alert"})
		return
	}
	c.JSON(http.StatusCreated, alertResponse(alert))
}

func UpdateJobAlert(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid alert ID"})
		return
	}

	var request common.UpdateJobAlertRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	store := getStore()
	ctx := c.Request.Context()
	if err := store.EnsureIndexes(ctx, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to prepare job alerts"})
		return
	}
	existing, err := store.GetAlert(ctx, userID, id)
	if errors.Is(err, ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job alert not found"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job alert"})
		return
	}

	hourUTC, weekdayUTC, err := scheduleConfigFromEnv()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Invalid alert schedule configuration"})
		return
	}
	now := nowFunc()
	nowTimestamp := timestamppb.New(now)
	sets := bson.M{
		"updated_at": nowTimestamp,
	}
	var snapshot *common.JobAlertSnapshot
	recomputeSchedule := false

	if request.Name != nil {
		name, valid := normalizeAlertName(request.GetName())
		if !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Alert name is required"})
			return
		}
		sets["name"] = name
		existing.Name = name
	}

	if request.Cadence != nil {
		cadence := request.GetCadence()
		if err := alerttime.ValidateCadence(cadence); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid cadence"})
			return
		}
		if existing.GetCadence() != cadence {
			sets["cadence"] = cadence
			existing.Cadence = cadence
			recomputeSchedule = true
		}
	}

	if request.Enabled != nil {
		enabled := request.GetEnabled()
		if enabled && !existing.GetEnabled() {
			verified, err := store.IsEmailVerified(ctx, userID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check email verification"})
				return
			}
			if !verified {
				c.JSON(http.StatusConflict, gin.H{"error": "Verify your email before enabling job alerts"})
				return
			}
			recomputeSchedule = true
		}
		if existing.GetEnabled() != enabled {
			sets["enabled"] = enabled
			existing.Enabled = enabled
		}
	}

	if request.Filter != nil {
		filter := jobfilter.FromProto(request.GetFilter())
		if err := filter.Validate(); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		existingFilter := jobfilter.FromProto(existing.GetFilter())
		if !existingFilter.Equal(filter) {
			if !checkAlertSnapshotRateLimit(c, userID) {
				return
			}
			trackedJobs, err := buildSnapshot(ctx, userID, filter)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to evaluate job alert filter"})
				return
			}
			existing.Filter = filter.ToProto()
			existing.TrackedJobCount = int32(len(trackedJobs))
			sets["filter"] = existing.GetFilter()
			sets["tracked_job_count"] = existing.GetTrackedJobCount()
			snapshot = &common.JobAlertSnapshot{
				AlertId:     existing.GetId(),
				TrackedJobs: trackedJobs,
				UpdatedAt:   nowTimestamp,
			}
		}
	}

	if recomputeSchedule {
		nextRun, err := alerttime.NextRun(now, existing.GetCadence(), hourUTC, weekdayUTC)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to compute alert schedule"})
			return
		}
		existing.NextRunAt = timestamppb.New(nextRun)
		sets["next_run_at"] = existing.GetNextRunAt()
	}

	if err := store.UpdateAlert(ctx, userID, id, sets, snapshot); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Job alert not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update job alert"})
		return
	}
	existing.UpdatedAt = nowTimestamp
	c.JSON(http.StatusOK, alertResponse(existing))
}

func DeleteJobAlert(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid alert ID"})
		return
	}
	store := getStore()
	ctx := c.Request.Context()
	if err := store.EnsureIndexes(ctx, userID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to prepare job alerts"})
		return
	}
	if err := store.DeleteAlert(ctx, userID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Job alert not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete job alert"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Job alert deleted successfully"})
}

// RemoveAlertsForIdentity removes alerts and snapshots scoped to an identity
// from the authenticated user's database.
func RemoveAlertsForIdentity(ctx context.Context, userID string, identityID string) error {
	store := getStore()
	if err := store.EnsureIndexes(ctx, userID); err != nil {
		return err
	}
	return store.DeleteAlertsByIdentity(ctx, userID, identityID)
}

func checkAlertSnapshotRateLimit(c *gin.Context, userID string) bool {
	perMinute := resolveAlertSnapshotRateLimitPerMinute()
	perDay := resolveAlertSnapshotRateLimitPerDay()
	reservation, err := reserveAlertSnapshot(c.Request.Context(), userID, perMinute, perDay)
	if err != nil {
		log.Printf("alert snapshot rate limit error (failing open): %v", err)
		return true
	}
	if reservation.Allowed {
		return true
	}
	retryAfter := reservation.RetryAfter
	if retryAfter <= 0 {
		retryAfter = time.Second
	}
	retrySeconds := int((retryAfter + time.Second - 1) / time.Second)
	if retrySeconds < 1 {
		retrySeconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(retrySeconds))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":               "Job alert updates are temporarily rate limited",
		"retry_after_seconds": retrySeconds,
	})
	return false
}

func normalizeAlertName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || len(name) > maxAlertNameLen {
		return "", false
	}
	return name, true
}

func alertResponse(alert *common.JobAlert) gin.H {
	filter := alert.GetFilter()
	return gin.H{
		"id":                alert.GetId(),
		"name":              alert.GetName(),
		"filter":            filterResponse(filter),
		"cadence":           alert.GetCadence(),
		"enabled":           alert.GetEnabled(),
		"tracked_job_count": alert.GetTrackedJobCount(),
		"last_checked_at":   alert.GetLastCheckedAt(),
		"last_notified_at":  alert.GetLastNotifiedAt(),
		"next_run_at":       alert.GetNextRunAt(),
		"created_at":        alert.GetCreatedAt(),
		"updated_at":        alert.GetUpdatedAt(),
	}
}

func filterResponse(filter *common.JobAlertFilter) gin.H {
	return gin.H{
		"identity_id":         filter.GetIdentityId(),
		"company_id":          filter.GetCompanyId(),
		"search":              filter.GetSearch(),
		"score_threshold":     filter.GetScoreThreshold(),
		"min_preferences_met": filter.GetMinPreferencesMet(),
		"remote_only":         filter.GetRemoteOnly(),
		"hide_closed":         filter.GetHideClosed(),
	}
}

func defaultBuildSnapshot(ctx context.Context, userID string, filter jobfilter.Filter) ([]*common.JobAlertTrackedJob, error) {
	client := db.GetDB()
	scoreCollection := client.Database(db.GetDatabaseName("job-preference-scores", userID)).Collection("job-preference-scores")
	scorePipeline := bson.A{}
	if filter.IdentityID != "" {
		scorePipeline = append(scorePipeline, bson.M{"$match": bson.M{"identity_id": filter.IdentityID}})
	}
	cursor, err := scoreCollection.Aggregate(ctx, scorePipeline)
	if err != nil {
		return nil, err
	}
	scores := []bson.M{}
	for cursor.Next(ctx) {
		var scoreDoc bson.M
		if err := cursor.Decode(&scoreDoc); err != nil {
			_ = cursor.Close(ctx)
			return nil, err
		}
		scores = append(scores, scoreDoc)
	}
	if err := cursor.Err(); err != nil {
		_ = cursor.Close(ctx)
		return nil, err
	}
	if err := cursor.Close(ctx); err != nil {
		return nil, err
	}
	scoreByJobID := jobfilter.BestScoresByJobID(scores, filter.IdentityID)

	jobsCollection := client.Database(db.GetDatabaseName("job-descriptions", "")).Collection("job-descriptions")
	jobsCursor, err := jobsCollection.Aggregate(ctx, bson.A{
		bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
		bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
	})
	if err != nil {
		return nil, err
	}
	defer jobsCursor.Close(ctx)

	tracked := []*common.JobAlertTrackedJob{}
	for jobsCursor.Next(ctx) {
		var doc bson.M
		if err := jobsCursor.Decode(&doc); err != nil {
			return nil, err
		}
		job := jobfilter.NormalizeJobDoc(doc)
		jobID := jobfilter.StringValue(job["id"])
		scoreDoc := scoreByJobID[jobID]
		if !jobfilter.Match(job, scoreDoc, filter) {
			continue
		}
		tracked = append(tracked, &common.JobAlertTrackedJob{
			JobId:         jobID,
			Title:         jobfilter.StringValue(job["title"]),
			CompanyName:   jobfilter.CompanyName(job),
			Location:      jobfilter.StringValue(job["location"]),
			SourceUrl:     jobfilter.StringValue(job["source_url"]),
			WeightedScore: jobfilter.ScoreWeightedValue(scoreDoc),
			IsOpen:        !jobfilter.IsClosed(job),
		})
	}
	if err := jobsCursor.Err(); err != nil {
		return nil, err
	}
	return jobfilter.SortAndCapTrackedJobs(tracked, resolveAlertMaxTrackedJobs()), nil
}
