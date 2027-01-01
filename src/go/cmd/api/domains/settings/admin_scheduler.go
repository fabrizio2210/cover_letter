package settings

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	globalSettingsCollection = "global_settings"
	crawlerSchedulerDocID    = "crawler_scheduler"
	defaultSchedulerStatus   = "coverletter:crawler:scheduler:status"
	defaultTriggerQueue      = "crawler_trigger_queue"
	activeCrawlerRunsKey     = "coverletter:crawler:active_runs"
)

type schedulerSettingDocument struct {
	ID                    string                 `bson:"_id"`
	ScheduledCrawlEnabled *bool                  `bson:"scheduled_crawl_enabled,omitempty"`
	UpdatedAt             *timestamppb.Timestamp `bson:"updated_at,omitempty"`
}

type schedulerStatusSnapshot struct {
	EnvEnabled       *bool                           `json:"env_enabled"`
	AdminEnabled     *bool                           `json:"admin_enabled"`
	EffectiveEnabled *bool                           `json:"effective_enabled"`
	Cron             *string                         `json:"cron"`
	Running          *bool                           `json:"running"`
	HeartbeatAt      *timestampWire                  `json:"heartbeat_at"`
	NextTickAt       *timestampWire                  `json:"next_tick_at"`
	LastTickAt       *timestampWire                  `json:"last_tick_at"`
	LastTickSummary  *crawlerSchedulerTickSummaryRaw `json:"last_tick_summary"`
}

type timestampWire struct {
	Seconds int64 `json:"seconds"`
	Nanos   int32 `json:"nanos"`
}

type crawlerSchedulerTickSummaryRaw struct {
	Status                string `json:"status"`
	ScannedDatabases      int32  `json:"scanned_databases"`
	ScannedIdentities     int32  `json:"scanned_identities"`
	Enqueued              int32  `json:"enqueued"`
	SkippedDisabled       int32  `json:"skipped_disabled"`
	SkippedNoRoles        int32  `json:"skipped_no_roles"`
	SkippedAlreadyRunning int32  `json:"skipped_already_running"`
	SkippedAlreadyQueued  int32  `json:"skipped_already_queued"`
	SkippedInvalid        int32  `json:"skipped_invalid"`
	Errors                int32  `json:"errors"`
}

var getAdminRedisClient = func() *redis.Client {
	return redisutil.NewClient()
}

func SetAdminRedisClientProvider(provider func() *redis.Client) {
	if provider == nil {
		return
	}
	getAdminRedisClient = provider
}

func globalDatabaseName() string {
	if name := os.Getenv("DB_NAME"); name != "" {
		return name
	}
	return "cover_letter_global"
}

func globalSettingsCollectionHandle() MongoCollectionIface {
	return getMongoClient().Database(globalDatabaseName()).Collection(globalSettingsCollection)
}

func loadCrawlerSchedulerSetting() (bool, *timestamppb.Timestamp, error) {
	var doc schedulerSettingDocument
	err := globalSettingsCollectionHandle().FindOne(
		context.Background(),
		bson.M{"_id": crawlerSchedulerDocID},
	).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return true, nil, nil
	}
	if err != nil {
		return true, nil, err
	}
	if doc.ScheduledCrawlEnabled == nil {
		return true, doc.UpdatedAt, nil
	}
	return *doc.ScheduledCrawlEnabled, doc.UpdatedAt, nil
}

func GetCrawlerSchedulerSettings(c *gin.Context) {
	enabled, updatedAt, err := loadCrawlerSchedulerSetting()
	if err != nil {
		log.Printf("failed to load crawler scheduler setting: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load scheduler settings"})
		return
	}
	c.JSON(http.StatusOK, buildCrawlerSchedulerResponse(enabled, updatedAt))
}

func UpdateCrawlerSchedulerSettings(c *gin.Context) {
	var request struct {
		ScheduledCrawlEnabled *bool `json:"scheduled_crawl_enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.ScheduledCrawlEnabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	now := timestamppb.New(nowFunc().UTC())
	_, err := globalSettingsCollectionHandle().UpdateOne(
		context.Background(),
		bson.M{"_id": crawlerSchedulerDocID},
		bson.M{"$set": bson.M{
			"scheduled_crawl_enabled": *request.ScheduledCrawlEnabled,
			"updated_at":              now,
		}},
		options.Update().SetUpsert(true),
	)
	if err != nil {
		log.Printf("failed to update crawler scheduler setting: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save scheduler settings"})
		return
	}
	c.JSON(http.StatusOK, buildCrawlerSchedulerResponse(*request.ScheduledCrawlEnabled, now))
}

func buildCrawlerSchedulerResponse(enabled bool, updatedAt *timestamppb.Timestamp) gin.H {
	response := gin.H{
		"scheduled_crawl_enabled": enabled,
		"env_enabled":             nil,
		"effective_enabled":       false,
		"env_override_active":     false,
		"scheduler_online":        false,
		"cron":                    nil,
		"running":                 nil,
		"heartbeat_at":            nil,
		"next_tick_at":            nil,
		"last_tick_at":            nil,
		"last_tick_summary":       nil,
		"queued_triggers":         int64(0),
		"active_runs":             int64(0),
		"updated_at":              updatedAt,
	}

	client := getAdminRedisClient()
	if client == nil {
		return response
	}
	ctx := context.Background()

	statusKey := os.Getenv("CRAWLER_SCHEDULER_STATUS_KEY")
	if statusKey == "" {
		statusKey = defaultSchedulerStatus
	}
	rawStatus, statusErr := client.Get(ctx, statusKey).Bytes()
	if statusErr == nil {
		var snapshot schedulerStatusSnapshot
		if json.Unmarshal(rawStatus, &snapshot) == nil {
			envEnabled := snapshot.EnvEnabled != nil && *snapshot.EnvEnabled
			response["scheduler_online"] = true
			response["env_enabled"] = envEnabled
			response["env_override_active"] = snapshot.EnvEnabled != nil && !*snapshot.EnvEnabled
			response["effective_enabled"] = envEnabled && enabled
			response["cron"] = snapshot.Cron
			response["running"] = snapshot.Running
			response["heartbeat_at"] = snapshot.HeartbeatAt
			response["next_tick_at"] = snapshot.NextTickAt
			response["last_tick_at"] = snapshot.LastTickAt
			response["last_tick_summary"] = snapshot.LastTickSummary
		}
	} else if !errors.Is(statusErr, redis.Nil) {
		log.Printf("failed to read crawler scheduler status: %v", statusErr)
		return response
	}

	queueName := os.Getenv("CRAWLER_TRIGGER_QUEUE_NAME")
	if queueName == "" {
		queueName = defaultTriggerQueue
	}
	if queued, err := client.ZCard(ctx, queueName).Result(); err == nil {
		response["queued_triggers"] = queued
	} else if !errors.Is(err, redis.Nil) {
		log.Printf("failed to read crawler trigger queue depth: %v", err)
	}
	if active, err := client.HLen(ctx, activeCrawlerRunsKey).Result(); err == nil {
		response["active_runs"] = active
	} else if !errors.Is(err, redis.Nil) {
		log.Printf("failed to read active crawl count: %v", err)
	}
	return response
}
