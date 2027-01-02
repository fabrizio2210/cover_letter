package crawls

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultCrawlerTriggerQueue             = "crawler_trigger_queue"
	defaultCrawlerProgressChannel          = "crawler_progress_channel"
	defaultScoringProgressChannel          = "scoring_progress_channel"
	defaultCrawlerYCombinatorQueue         = "crawler_ycombinator_queue"
	defaultCrawlerHackerNewsQueue          = "crawler_hackernews_queue"
	defaultCrawlerATSExtractionQueue       = "crawler_ats_job_extraction_queue"
	defaultCrawlerLevelsfyiQueue           = "crawler_levelsfyi_queue"
	defaultCrawler4DayWeekQueue            = "crawler_4dayweek_queue"
	defaultCrawlerEnrichmentAtsQueue       = "enrichment_ats_enrichment_queue"
	defaultEnrichmentHeuristicCareersQueue = "enrichment_heuristic_careers_queue"
	defaultEnrichmentRetiringJobsQueue     = "enrichment_retiring_jobs_queue"
	defaultJobScoringQueue                 = "job_scoring_queue"
	statsCollectionName                    = "stats"
	workflowCountersDocID                  = "crawler_workflow_cumulative_jobs"
	workflowCountersField                  = "discovered_jobs_by_workflow"

	workflowCrawlerYCombinator   = "crawler_ycombinator"
	workflowCrawlerHackerNews    = "crawler_hackernews"
	workflowCrawlerLevelsfyi     = "crawler_levelsfyi"
	workflowCrawler4DayWeek      = "crawler_4dayweek"
	workflowCrawlerATSExtraction = "crawler_ats_job_extraction"
)

var dashboardWorkflowOrder = []string{
	workflowCrawlerYCombinator,
	workflowCrawlerHackerNews,
	workflowCrawlerLevelsfyi,
	workflowCrawler4DayWeek,
	workflowCrawlerATSExtraction,
}

type MongoClientIface interface {
	Database(name string) MongoDatabaseIface
}

type MongoDatabaseIface interface {
	Collection(name string) MongoCollectionIface
}

type MongoCollectionIface interface {
	Aggregate(ctx context.Context, pipeline interface{}) (MongoCursorIface, error)
	FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface
}

type MongoCursorIface interface {
	Next(ctx context.Context) bool
	Decode(v interface{}) error
	Close(ctx context.Context) error
}

type MongoSingleResultIface interface {
	Decode(v interface{}) error
}

type crawlSubscriber struct {
	channel    chan *models.CrawlProgress
	userID     string
	identityID string
}

type scoringSubscriber struct {
	channel    chan *models.ScoringProgress
	userID     string
	identityID string
}

type crawlProgressHub struct {
	mu                    sync.RWMutex
	snapshots             map[string]*models.CrawlProgress
	latestStatsByWorkflow map[string]lastRunWorkflowStatsItem
	latestCompletedAt     *timestamppb.Timestamp
	subscribers           map[int]*crawlSubscriber
	nextID                int
	bridgeOnce            sync.Once
}

type scoringProgressHub struct {
	mu          sync.RWMutex
	snapshots   map[string]*models.ScoringProgress
	subscribers map[int]*scoringSubscriber
	nextID      int
	bridgeOnce  sync.Once
}

var crawlHub = &crawlProgressHub{
	snapshots:             make(map[string]*models.CrawlProgress),
	latestStatsByWorkflow: make(map[string]lastRunWorkflowStatsItem),
	subscribers:           make(map[int]*crawlSubscriber),
}

var scoringHub = &scoringProgressHub{
	snapshots:   make(map[string]*models.ScoringProgress),
	subscribers: make(map[int]*scoringSubscriber),
}

var getMongoClient = func() MongoClientIface {
	return &realMongoClient{client: db.GetDB()}
}

var getRedisClient = func() *redis.Client {
	return redisutil.NewClient()
}

var queuePush = func(ctx context.Context, queueName string, payload []byte) error {
	return defaultRedisClient().RPush(ctx, queueName, payload).Err()
}

var subscribeChannel = func(ctx context.Context, channelName string) (<-chan *redis.Message, func() error) {
	pubsub := defaultRedisClient().Subscribe(ctx, channelName)
	return pubsub.Channel(), pubsub.Close
}

func SetMongoClientProvider(provider func() MongoClientIface) {
	if provider == nil {
		return
	}
	getMongoClient = provider
}

func SetQueuePushProvider(provider func(ctx context.Context, queueName string, payload []byte) error) {
	if provider == nil {
		return
	}
	queuePush = provider
}

func SetSubscribeChannelProvider(provider func(ctx context.Context, channelName string) (<-chan *redis.Message, func() error)) {
	if provider == nil {
		return
	}
	subscribeChannel = provider
}

func SetRedisClientProvider(provider func() *redis.Client) {
	if provider == nil {
		return
	}
	getRedisClient = provider
}

func defaultRedisClient() *redis.Client {
	return getRedisClient()
}

type realMongoClient struct{ client *mongo.Client }

func (r *realMongoClient) Database(name string) MongoDatabaseIface {
	return &realMongoDatabase{db: r.client.Database(name)}
}

type realMongoDatabase struct{ db *mongo.Database }

func (r *realMongoDatabase) Collection(name string) MongoCollectionIface {
	return &realMongoCollection{col: r.db.Collection(name)}
}

type realMongoCollection struct{ col *mongo.Collection }

func (r *realMongoCollection) Aggregate(ctx context.Context, pipeline interface{}) (MongoCursorIface, error) {
	cur, err := r.col.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	return &realMongoCursor{cur: cur}, nil
}

func (r *realMongoCollection) FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface {
	return r.col.FindOne(ctx, filter)
}

type realMongoCursor struct{ cur *mongo.Cursor }

func (r *realMongoCursor) Next(ctx context.Context) bool   { return r.cur.Next(ctx) }
func (r *realMongoCursor) Decode(v interface{}) error      { return r.cur.Decode(v) }
func (r *realMongoCursor) Close(ctx context.Context) error { return r.cur.Close(ctx) }

func TriggerCrawl(c *gin.Context) {
	ensureCrawlProgressBridge()

	var req models.CrawlTriggerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	identityID := req.IdentityId
	identityOID, err := primitive.ObjectIDFromHex(identityID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid identity_id"})
		return
	}

	userIDRaw, _ := c.Get("userId")
	userIDStr, _ := userIDRaw.(string)

	{
		dbName := db.GetDatabaseName("identities", userIDStr)
		collection := getMongoClient().Database(dbName).Collection("identities")
		var identity bson.M
		if err := collection.FindOne(context.Background(), bson.M{"_id": identityOID}).Decode(&identity); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Identity not found"})
			return
		}
		roles, _ := identity["roles"].(bson.A)
		if len(roles) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Identity has no roles configured; crawl refused"})
			return
		}
	}

	if active, ok := crawlHub.findActiveByIdentity(identityID, isCrawlBlockingWorkflowSnapshot); ok {
		c.JSON(http.StatusConflict, gin.H{
			"error":       "A crawl is already running for this identity",
			"run_id":      active.RunId,
			"identity_id": active.IdentityId,
			"status":      active.Status,
		})
		return
	}

	if redisClient := defaultRedisClient(); redisClient != nil {
		pruneStaleActiveRuns(context.Background(), redisClient)
		activeRunID, err := redisClient.Get(context.Background(), activeIdentityPrefix+identityID).Result()
		if err == nil && activeRunID != "" {
			c.JSON(http.StatusConflict, gin.H{
				"error":       "A crawl is already running for this identity",
				"run_id":      activeRunID,
				"identity_id": identityID,
				"status":      "running",
			})
			return
		}
		if err != nil && !errors.Is(err, redis.Nil) {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check active crawl state"})
			return
		}
	}

	now := time.Now().UTC()
	runID := primitive.NewObjectID().Hex()
	queuedSnapshot := &models.CrawlProgress{
		RunId:          runID,
		IdentityId:     identityID,
		UserId:         userIDStr,
		Status:         "queued",
		Workflow:       "queued",
		Message:        "Waiting for worker pickup",
		EstimatedTotal: 4,
		Completed:      0,
		Percent:        0,
		UpdatedAt:      timestampPtr(now),
		StartedAt:      nil,
		FinishedAt:     nil,
		Reason:         "",
	}

	payload := &models.CrawlTriggerQueuePayload{
		RunId:         runID,
		IdentityId:    identityID,
		UserId:        userIDStr,
		RequestedAt:   timestamppb.New(now),
		TriggerSource: "manual",
	}

	queueName := triggerQueueName()
	outcome, err := triggerEnqueue(context.Background(), queueName, payload)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to queue crawl"})
		return
	}

	switch outcome.Outcome {
	case "active":
		c.JSON(http.StatusConflict, gin.H{
			"error":       "A crawl is already running for this identity",
			"run_id":      outcome.RunID,
			"identity_id": identityID,
			"status":      "running",
		})
		return
	case "manual_duplicate":
		c.JSON(http.StatusConflict, gin.H{
			"error":       "A crawl is already queued for this identity",
			"run_id":      outcome.RunID,
			"identity_id": identityID,
			"status":      "queued",
		})
		return
	case "cooldown":
		seconds := crawlRetryAfterSeconds(outcome.RetryAfter)
		c.Header("Retry-After", strconv.Itoa(seconds))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error":               "Crawl cooldown is active for this identity",
			"identity_id":         identityID,
			"retry_after_seconds": seconds,
		})
		return
	case "rate_hour", "rate_day":
		seconds := crawlRetryAfterSeconds(outcome.RetryAfter)
		c.Header("Retry-After", strconv.Itoa(seconds))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error":               "Manual crawl rate limit exceeded",
			"retry_after_seconds": seconds,
		})
		return
	case "queued_limit":
		seconds := crawlRetryAfterSeconds(outcome.RetryAfter)
		c.Header("Retry-After", strconv.Itoa(seconds))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error":               "Too many queued manual crawls",
			"retry_after_seconds": seconds,
		})
		return
	case "queue_full":
		seconds := crawlRetryAfterSeconds(outcome.RetryAfter)
		c.Header("Retry-After", strconv.Itoa(seconds))
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error":               "Crawl queue is saturated",
			"retry_after_seconds": seconds,
		})
		return
	case "promoted":
		c.JSON(http.StatusAccepted, gin.H{
			"message":     "Crawl queued successfully",
			"run_id":      outcome.RunID,
			"identity_id": identityID,
			"status":      "queued",
		})
		return
	}

	crawlHub.publish(queuedSnapshot)
	c.JSON(http.StatusAccepted, gin.H{"message": "Crawl queued successfully", "run_id": runID, "identity_id": identityID, "status": "queued"})
}

func crawlRetryAfterSeconds(duration time.Duration) int {
	if duration <= 0 {
		return 1
	}
	seconds := int((duration + time.Second - 1) / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

func authenticatedUserID(c *gin.Context) (string, bool) {
	userIDRaw, _ := c.Get("userId")
	userID, _ := userIDRaw.(string)
	return userID, strings.TrimSpace(userID) != ""
}

func GetActiveCrawls(c *gin.Context) {
	ensureCrawlProgressBridge()
	userID, ok := authenticatedUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	identityID := c.Query("identity_id")
	c.JSON(http.StatusOK, crawlHub.listSnapshotsForUser(userID, identityID))
}

func GetLastRunWorkflowStats(c *gin.Context) {
	ensureCrawlProgressBridge()

	if doc, found, err := readPersistedWorkflowLastRuns(c.Request.Context()); err == nil && found {
		completedAt, items := persistedLastRunWorkflowStats(doc)
		if len(items) > 0 {
			c.JSON(http.StatusOK, lastRunWorkflowStatsResponse{CompletedAt: completedAt, Workflows: items})
			return
		}
	}

	completedAt, items := crawlHub.lastRunWorkflowStats()
	if len(items) == 0 {
		c.JSON(http.StatusOK, lastRunWorkflowStatsResponse{CompletedAt: nil, Workflows: []lastRunWorkflowStatsItem{}})
		return
	}

	c.JSON(http.StatusOK, lastRunWorkflowStatsResponse{CompletedAt: completedAt, Workflows: items})
}

func GetWorkflowCumulativeJobs(c *gin.Context) {
	dbName := db.GetDatabaseName(statsCollectionName, "")

	statsCollection := getMongoClient().Database(dbName).Collection(statsCollectionName)
	var statsDoc bson.M
	err := statsCollection.FindOne(context.Background(), bson.M{"_id": workflowCountersDocID}).Decode(&statsDoc)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			c.JSON(http.StatusOK, workflowCumulativeJobsResponse{Workflows: defaultWorkflowCumulativeJobs()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load cumulative workflow counters"})
		return
	}

	rawByWorkflow := bsonFieldMap(statsDoc, workflowCountersField)
	rawInsertedJobs := bsonFieldMap(statsDoc, insertedJobsByWorkflowField)
	rawUpdatedJobs := bsonFieldMap(statsDoc, updatedJobsByWorkflowField)
	rawDiscoveredCompanies := bsonFieldMap(statsDoc, discoveredCompaniesByWorkflowField)
	rawInsertedCompanies := bsonFieldMap(statsDoc, insertedCompaniesByWorkflowField)
	rawUpdatedCompanies := bsonFieldMap(statsDoc, updatedCompaniesByWorkflowField)

	workflows := defaultWorkflowCumulativeJobs()
	for idx := range workflows {
		workflowID := workflows[idx].WorkflowID
		workflows[idx].DiscoveredJobsCumulative = clampNonNegative(toInt32(rawByWorkflow[workflowID]))
		workflows[idx].InsertedJobsCumulative = clampNonNegative(toInt32(rawInsertedJobs[workflowID]))
		workflows[idx].UpdatedJobsCumulative = clampNonNegative(toInt32(rawUpdatedJobs[workflowID]))
		workflows[idx].DiscoveredCompaniesCumulative = clampNonNegative(toInt32(rawDiscoveredCompanies[workflowID]))
		workflows[idx].InsertedCompaniesCumulative = clampNonNegative(toInt32(rawInsertedCompanies[workflowID]))
		workflows[idx].UpdatedCompaniesCumulative = clampNonNegative(toInt32(rawUpdatedCompanies[workflowID]))
	}

	c.JSON(http.StatusOK, workflowCumulativeJobsResponse{Workflows: workflows})
}

func bsonFieldMap(doc bson.M, field string) bson.M {
	if raw, ok := doc[field].(bson.M); ok && raw != nil {
		return raw
	}
	if alt, ok := doc[field].(map[string]interface{}); ok {
		return bson.M(alt)
	}
	return bson.M{}
}

func buildActivitySummary(identityID string, activeCrawls []*models.CrawlProgress) activitySummaryResponse {
	activeWorkflows := make([]activeWorkflowItem, 0)
	for _, crawl := range activeCrawls {
		if (crawl.Status == "queued" || crawl.Status == "running") && isCrawlBlockingWorkflowSnapshot(crawl) {
			workflowID := crawl.WorkflowId
			if workflowID == "" {
				workflowID = crawl.Workflow
			}
			activeWorkflows = append(activeWorkflows, activeWorkflowItem{
				WorkflowID: workflowID,
				Status:     crawl.Status,
				Message:    crawl.Message,
			})
		}
	}

	// Queue depths are global Redis results, not identity-scoped.
	queues := getQueueNames()
	queueDepths := getQueueDepths(queues)

	return activitySummaryResponse{
		IdentityID:      identityID,
		ActiveWorkflows: activeWorkflows,
		GlobalQueueDepth: activityQueueDepth{
			CrawlerTrigger:             queueDepths[queueCrawlerTrigger],
			CrawlerYCombinator:         queueDepths[queueCrawlerYCombinator],
			CrawlerHackerNews:          queueDepths[queueCrawlerHackerNews],
			CrawlerATSExtraction:       queueDepths[queueCrawlerATSExtraction],
			CrawlerLevelsfyi:           queueDepths[queueCrawlerLevelsfyi],
			Crawler4DayWeek:            queueDepths[queueCrawler4DayWeek],
			CrawlerEnrichmentAts:       queueDepths[queueCrawlerEnrichmentAts],
			EnrichmentHeuristicCareers: queueDepths[queueEnrichmentHeuristicCareers],
			EnrichmentRetiringJobs:     queueDepths[queueEnrichmentRetiringJobs],
			JobScoring:                 queueDepths[queueJobScoring],
		},
	}
}

func GetActivitySummary(c *gin.Context) {
	ensureCrawlProgressBridge()
	ensureScoringProgressBridge()

	userID, ok := authenticatedUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	identityID := c.Query("identity_id")
	c.JSON(http.StatusOK, buildActivitySummary(identityID, crawlHub.listSnapshotsForUser(userID, identityID)))
}

// Admin telemetry handlers stay global and are protected by the admin JWT middleware.
func GetAdminActivitySummary(c *gin.Context) {
	ensureCrawlProgressBridge()
	ensureScoringProgressBridge()

	identityID := c.Query("identity_id")
	c.JSON(http.StatusOK, buildActivitySummary(identityID, crawlHub.listSnapshots(identityID)))
}

func GetAdminLastRunWorkflowStats(c *gin.Context) {
	GetLastRunWorkflowStats(c)
}

func GetAdminWorkflowCumulativeJobs(c *gin.Context) {
	GetWorkflowCumulativeJobs(c)
}

func StreamCrawlProgress(c *gin.Context) {
	ensureCrawlProgressBridge()

	userID, ok := authenticatedUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	identityID := c.Query("identity_id")

	middleware.PrepareSSE(c)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	subscriberID, subscriber := crawlHub.subscribe(userID, identityID)
	defer crawlHub.unsubscribe(subscriberID)

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case snapshot, ok := <-subscriber:
			if !ok {
				return
			}
			payload, err := json.Marshal(snapshot)
			if err != nil {
				continue
			}
			if _, err := c.Writer.Write([]byte("event: crawl-progress\n")); err != nil {
				return
			}
			if _, err := c.Writer.Write([]byte("data: ")); err != nil {
				return
			}
			if _, err := c.Writer.Write(payload); err != nil {
				return
			}
			if _, err := c.Writer.Write([]byte("\n\n")); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

func GetActiveScoring(c *gin.Context) {
	ensureScoringProgressBridge()
	userID, ok := authenticatedUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	identityID := c.Query("identity_id")
	c.JSON(http.StatusOK, scoringHub.listSnapshotsForUser(userID, identityID))
}

func StreamScoringProgress(c *gin.Context) {
	ensureScoringProgressBridge()

	userID, ok := authenticatedUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	identityID := c.Query("identity_id")

	middleware.PrepareSSE(c)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	subscriberID, subscriber := scoringHub.subscribe(userID, identityID)
	defer scoringHub.unsubscribe(subscriberID)

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case snapshot, ok := <-subscriber:
			if !ok {
				return
			}
			payload, err := json.Marshal(snapshot)
			if err != nil {
				continue
			}
			if _, err := c.Writer.Write([]byte("event: scoring-progress\n")); err != nil {
				return
			}
			if _, err := c.Writer.Write([]byte("data: ")); err != nil {
				return
			}
			if _, err := c.Writer.Write(payload); err != nil {
				return
			}
			if _, err := c.Writer.Write([]byte("\n\n")); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

func ensureCrawlProgressBridge() {
	crawlHub.bridgeOnce.Do(func() {
		go func() {
			for {
				channelName := os.Getenv("CRAWLER_PROGRESS_CHANNEL_NAME")
				if channelName == "" {
					channelName = defaultCrawlerProgressChannel
				}

				channel, closeFn := subscribeChannel(context.Background(), channelName)
				for message := range channel {
					var snapshot models.CrawlProgress
					if err := json.Unmarshal([]byte(message.Payload), &snapshot); err != nil {
						log.Printf("failed to decode crawl progress event: %v", err)
						continue
					}
					crawlHub.publish(&snapshot)
				}

				if closeFn != nil {
					if err := closeFn(); err != nil && err != redis.Nil {
						log.Printf("failed to close crawl progress subscription: %v", err)
					}
				}
				time.Sleep(500 * time.Millisecond)
			}
		}()
	})
}

func ensureScoringProgressBridge() {
	scoringHub.bridgeOnce.Do(func() {
		go func() {
			for {
				channelName := os.Getenv("SCORING_PROGRESS_CHANNEL_NAME")
				if channelName == "" {
					channelName = defaultScoringProgressChannel
				}

				channel, closeFn := subscribeChannel(context.Background(), channelName)
				for message := range channel {
					var snapshot models.ScoringProgress
					if err := json.Unmarshal([]byte(message.Payload), &snapshot); err != nil {
						log.Printf("failed to decode scoring progress event: %v", err)
						continue
					}
					scoringHub.publish(&snapshot)
				}

				if closeFn != nil {
					if err := closeFn(); err != nil && err != redis.Nil {
						log.Printf("failed to close scoring progress subscription: %v", err)
					}
				}
				time.Sleep(500 * time.Millisecond)
			}
		}()
	})
}

func crawlSubscriberMatches(subscriber *crawlSubscriber, snapshot *models.CrawlProgress) bool {
	if subscriber == nil || snapshot == nil {
		return false
	}
	if subscriber.userID == "" || snapshot.UserId == "" || subscriber.userID != snapshot.UserId {
		return false
	}
	if subscriber.identityID != "" && subscriber.identityID != snapshot.IdentityId {
		return false
	}
	return true
}

func scoringSubscriberMatches(subscriber *scoringSubscriber, snapshot *models.ScoringProgress) bool {
	if subscriber == nil || snapshot == nil {
		return false
	}
	if subscriber.userID == "" || snapshot.UserId == "" || subscriber.userID != snapshot.UserId {
		return false
	}
	if subscriber.identityID != "" && subscriber.identityID != snapshot.IdentityId {
		return false
	}
	return true
}

func (h *crawlProgressHub) publish(snapshot *models.CrawlProgress) {
	normalized := normalizeCrawlProgress(cloneCrawlProgress(snapshot))

	h.mu.Lock()
	h.snapshots[crawlSnapshotKey(normalized)] = normalized
	h.updateWorkflowStatsLocked(normalized)
	subscribers := make([]*crawlSubscriber, 0, len(h.subscribers))
	for _, subscriber := range h.subscribers {
		if crawlSubscriberMatches(subscriber, normalized) {
			subscribers = append(subscribers, subscriber)
		}
	}
	h.mu.Unlock()

	for _, subscriber := range subscribers {
		broadcast := cloneCrawlProgress(normalized)
		select {
		case subscriber.channel <- broadcast:
		default:
		}
	}
}

func (h *crawlProgressHub) subscribe(userID, identityID string) (int, chan *models.CrawlProgress) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	channel := make(chan *models.CrawlProgress, 16)
	h.subscribers[id] = &crawlSubscriber{channel: channel, userID: userID, identityID: identityID}
	return id, channel
}

func (h *scoringProgressHub) publish(snapshot *models.ScoringProgress) {
	normalized := normalizeScoringProgress(cloneScoringProgress(snapshot))

	h.mu.Lock()
	h.snapshots[normalized.RunId] = normalized
	subscribers := make([]*scoringSubscriber, 0, len(h.subscribers))
	for _, subscriber := range h.subscribers {
		if scoringSubscriberMatches(subscriber, normalized) {
			subscribers = append(subscribers, subscriber)
		}
	}
	h.mu.Unlock()

	for _, subscriber := range subscribers {
		broadcast := cloneScoringProgress(normalized)
		select {
		case subscriber.channel <- broadcast:
		default:
		}
	}
}

func (h *scoringProgressHub) subscribe(userID, identityID string) (int, chan *models.ScoringProgress) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	channel := make(chan *models.ScoringProgress, 16)
	h.subscribers[id] = &scoringSubscriber{channel: channel, userID: userID, identityID: identityID}
	return id, channel
}

func (h *scoringProgressHub) unsubscribe(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if subscriber, ok := h.subscribers[id]; ok {
		delete(h.subscribers, id)
		close(subscriber.channel)
	}
}

func (h *scoringProgressHub) listSnapshots(identityID string) []*models.ScoringProgress {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]*models.ScoringProgress, 0, len(h.snapshots))
	for _, snapshot := range h.snapshots {
		if identityID != "" && snapshot.IdentityId != identityID {
			continue
		}
		result = append(result, cloneScoringProgress(snapshot))
	}
	return result
}

func (h *scoringProgressHub) listSnapshotsForUser(userID, identityID string) []*models.ScoringProgress {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]*models.ScoringProgress, 0)
	for _, snapshot := range h.snapshots {
		if userID == "" || snapshot.UserId == "" || snapshot.UserId != userID {
			continue
		}
		if identityID != "" && snapshot.IdentityId != identityID {
			continue
		}
		result = append(result, cloneScoringProgress(snapshot))
	}
	return result
}

func (h *crawlProgressHub) unsubscribe(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if subscriber, ok := h.subscribers[id]; ok {
		delete(h.subscribers, id)
		close(subscriber.channel)
	}
}

func (h *crawlProgressHub) listSnapshots(identityID string) []*models.CrawlProgress {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]*models.CrawlProgress, 0, len(h.snapshots))
	for _, snapshot := range h.snapshots {
		if h.isSupersededQueuedLifecycleSnapshotLocked(snapshot) {
			continue
		}
		if identityID != "" && snapshot.IdentityId != identityID {
			continue
		}
		result = append(result, cloneCrawlProgress(snapshot))
	}

	sort.Slice(result, func(i, j int) bool {
		left := timestampSeconds(result[i].UpdatedAt)
		right := timestampSeconds(result[j].UpdatedAt)
		if left == right {
			return result[i].RunId < result[j].RunId
		}
		return left > right
	})

	return result
}

func (h *crawlProgressHub) listSnapshotsForUser(userID, identityID string) []*models.CrawlProgress {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]*models.CrawlProgress, 0)
	for _, snapshot := range h.snapshots {
		if userID == "" || snapshot.UserId == "" || snapshot.UserId != userID {
			continue
		}
		if h.isSupersededQueuedLifecycleSnapshotLocked(snapshot) {
			continue
		}
		if identityID != "" && snapshot.IdentityId != identityID {
			continue
		}
		result = append(result, cloneCrawlProgress(snapshot))
	}

	sort.Slice(result, func(i, j int) bool {
		left := timestampSeconds(result[i].UpdatedAt)
		right := timestampSeconds(result[j].UpdatedAt)
		if left == right {
			return result[i].RunId < result[j].RunId
		}
		return left > right
	})

	return result
}

func (h *crawlProgressHub) findActiveByIdentity(identityID string, includeSnapshot ...func(*models.CrawlProgress) bool) (*models.CrawlProgress, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var shouldInclude func(*models.CrawlProgress) bool
	if len(includeSnapshot) > 0 {
		shouldInclude = includeSnapshot[0]
	}
	var latest *models.CrawlProgress
	for _, snapshot := range h.snapshots {
		if h.isSupersededQueuedLifecycleSnapshotLocked(snapshot) {
			continue
		}
		if snapshot.IdentityId != identityID {
			continue
		}
		if shouldInclude != nil && !shouldInclude(snapshot) {
			continue
		}
		if snapshot.Status == "queued" || snapshot.Status == "running" {
			if latest == nil || timestampSeconds(snapshot.UpdatedAt) > timestampSeconds(latest.UpdatedAt) {
				latest = snapshot
			}
		}
	}
	if latest == nil {
		return nil, false
	}
	return cloneCrawlProgress(latest), true
}

func (h *crawlProgressHub) isSupersededQueuedLifecycleSnapshotLocked(snapshot *models.CrawlProgress) bool {
	if !isQueuedLifecycleSnapshot(snapshot) {
		return false
	}

	for _, other := range h.snapshots {
		if other == nil || other == snapshot {
			continue
		}
		if other.RunId != snapshot.RunId {
			continue
		}
		if other.WorkflowRunId != "" || other.WorkflowId != "" {
			return true
		}
	}

	return false
}

func (h *crawlProgressHub) lastRunWorkflowStats() (*timestamppb.Timestamp, []lastRunWorkflowStatsItem) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	completedAt := h.latestCompletedAt

	if len(h.latestStatsByWorkflow) == 0 && len(h.snapshots) > 0 {
		tmp := make(map[string]lastRunWorkflowStatsItem)
		tmpTimestamps := make(map[string]int64)
		for _, snapshot := range h.snapshots {
			if snapshot.Status == "completed" && isCrawlerWorkflow(snapshot.WorkflowId) {
				t := timestampSeconds(snapshot.UpdatedAt)
				if prev, seen := tmpTimestamps[snapshot.WorkflowId]; !seen || t > prev {
					tmpTimestamps[snapshot.WorkflowId] = t
					tmp[snapshot.WorkflowId] = workflowCountersForSnapshot(snapshot.WorkflowId, snapshot)
					completedAt = snapshot.UpdatedAt
				}
			}
		}
		if len(tmp) == 0 {
			return nil, []lastRunWorkflowStatsItem{}
		}
		items := make([]lastRunWorkflowStatsItem, 0, len(dashboardWorkflowOrder))
		for _, workflowID := range dashboardWorkflowOrder {
			if item, ok := tmp[workflowID]; ok {
				items = append(items, item)
			}
		}
		return cloneTimestamp(completedAt), items
	}

	if len(h.latestStatsByWorkflow) == 0 {
		return nil, []lastRunWorkflowStatsItem{}
	}

	items := make([]lastRunWorkflowStatsItem, 0, len(dashboardWorkflowOrder))
	for _, workflowID := range dashboardWorkflowOrder {
		if item, ok := h.latestStatsByWorkflow[workflowID]; ok {
			items = append(items, item)
		}
	}

	return cloneTimestamp(completedAt), items
}

func (h *crawlProgressHub) updateWorkflowStatsLocked(snapshot *models.CrawlProgress) {
	if snapshot == nil || snapshot.RunId == "" {
		return
	}

	if snapshot.Status != "completed" || !isCrawlerWorkflow(snapshot.WorkflowId) {
		return
	}

	workflowID := snapshot.WorkflowId
	h.latestStatsByWorkflow[workflowID] = workflowCountersForSnapshot(workflowID, snapshot)

	if h.latestCompletedAt == nil || timestampSeconds(snapshot.UpdatedAt) >= timestampSeconds(h.latestCompletedAt) {
		h.latestCompletedAt = cloneTimestamp(snapshot.UpdatedAt)
	}
}

func crawlSnapshotKey(snapshot *models.CrawlProgress) string {
	if snapshot == nil {
		return ""
	}
	if snapshot.WorkflowRunId != "" {
		return "workflow-run:" + snapshot.WorkflowRunId
	}
	if snapshot.RunId != "" {
		return "run:" + snapshot.RunId + ":lifecycle"
	}
	return "identity:" + snapshot.IdentityId + ":workflow:" + snapshot.Workflow + ":status:" + snapshot.Status
}

func isQueuedLifecycleSnapshot(snapshot *models.CrawlProgress) bool {
	if snapshot == nil {
		return false
	}

	return snapshot.RunId != "" && snapshot.WorkflowRunId == "" && snapshot.WorkflowId == "" && snapshot.Workflow == "queued"
}

func isCrawlBlockingWorkflowSnapshot(snapshot *models.CrawlProgress) bool {
	if snapshot == nil {
		return false
	}

	workflowID := snapshot.WorkflowId
	if workflowID == "" {
		workflowID = snapshot.Workflow
	}

	if workflowID == "" || workflowID == "queued" || workflowID == "finalizing" {
		return true
	}

	return strings.HasPrefix(workflowID, "crawler_")
}

func isCrawlerWorkflow(workflowID string) bool {
	switch workflowID {
	case workflowCrawlerYCombinator, workflowCrawlerHackerNews, workflowCrawlerLevelsfyi, workflowCrawler4DayWeek, workflowCrawlerATSExtraction:
		return true
	default:
		return false
	}
}

func workflowCountersForSnapshot(workflowID string, snapshot *models.CrawlProgress) lastRunWorkflowStatsItem {
	item := lastRunWorkflowStatsItem{WorkflowID: workflowID}
	discovered := clampNonNegative(snapshot.Completed)

	switch workflowID {
	case workflowCrawlerYCombinator, workflowCrawlerHackerNews:
		item.DiscoveredJobs = 0
		item.DiscoveredCompanies = discovered
	case workflowCrawlerATSExtraction:
		item.DiscoveredJobs = discovered
		item.DiscoveredCompanies = 0
	case workflowCrawlerLevelsfyi, workflowCrawler4DayWeek:
		item.DiscoveredJobs = discovered
		item.DiscoveredCompanies = discovered
	default:
		item.DiscoveredJobs = 0
		item.DiscoveredCompanies = 0
	}

	return item
}

func clampNonNegative(value int32) int32 {
	if value < 0 {
		return 0
	}
	return value
}

func timestampSeconds(ts *timestamppb.Timestamp) int64 {
	if ts == nil {
		return 0
	}
	return ts.Seconds
}

func cloneTimestamp(ts *timestamppb.Timestamp) *timestamppb.Timestamp {
	if ts == nil {
		return nil
	}
	cloned, ok := proto.Clone(ts).(*timestamppb.Timestamp)
	if !ok {
		return nil
	}
	return cloned
}

type lastRunWorkflowStatsResponse struct {
	CompletedAt *timestamppb.Timestamp     `json:"completed_at"`
	Workflows   []lastRunWorkflowStatsItem `json:"workflows"`
}

type workflowCumulativeJobsResponse struct {
	Workflows []workflowCumulativeJobsItem `json:"workflows"`
}

type workflowCumulativeJobsItem struct {
	WorkflowID                    string `json:"workflow_id"`
	DiscoveredJobsCumulative      int32  `json:"discovered_jobs_cumulative"`
	InsertedJobsCumulative        int32  `json:"inserted_jobs_cumulative"`
	UpdatedJobsCumulative         int32  `json:"updated_jobs_cumulative"`
	DiscoveredCompaniesCumulative int32  `json:"discovered_companies_cumulative"`
	InsertedCompaniesCumulative   int32  `json:"inserted_companies_cumulative"`
	UpdatedCompaniesCumulative    int32  `json:"updated_companies_cumulative"`
}

func defaultWorkflowCumulativeJobs() []workflowCumulativeJobsItem {
	items := make([]workflowCumulativeJobsItem, 0, len(dashboardWorkflowOrder))
	for _, workflowID := range dashboardWorkflowOrder {
		items = append(items, workflowCumulativeJobsItem{WorkflowID: workflowID, DiscoveredJobsCumulative: 0})
	}
	return items
}

func toInt32(value interface{}) int32 {
	switch typed := value.(type) {
	case int:
		return int32(typed)
	case int32:
		return typed
	case int64:
		return int32(typed)
	case float64:
		return int32(typed)
	case float32:
		return int32(typed)
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 32)
		if err != nil {
			return 0
		}
		return int32(parsed)
	default:
		return 0
	}
}

type lastRunWorkflowStatsItem struct {
	WorkflowID          string                 `json:"workflow_id"`
	DiscoveredJobs      int32                  `json:"discovered_jobs"`
	DiscoveredCompanies int32                  `json:"discovered_companies"`
	InsertedJobs        int32                  `json:"inserted_jobs"`
	UpdatedJobs         int32                  `json:"updated_jobs"`
	InsertedCompanies   int32                  `json:"inserted_companies"`
	UpdatedCompanies    int32                  `json:"updated_companies"`
	RunID               string                 `json:"run_id,omitempty"`
	CompletedAt         *timestamppb.Timestamp `json:"completed_at,omitempty"`
	DurationMs          int64                  `json:"duration_ms,omitempty"`
	Status              string                 `json:"status,omitempty"`
}

func normalizeCrawlProgress(snapshot *models.CrawlProgress) *models.CrawlProgress {
	if snapshot.Percent < 0 {
		snapshot.Percent = 0
	}
	if snapshot.Percent > 100 {
		snapshot.Percent = 100
	}
	if snapshot.UpdatedAt == nil {
		snapshot.UpdatedAt = timestampPtr(time.Now().UTC())
	}
	if snapshot.Status == "running" && snapshot.StartedAt == nil {
		snapshot.StartedAt = snapshot.UpdatedAt
	}
	if (snapshot.Status == "completed" || snapshot.Status == "failed" || snapshot.Status == "rejected") && snapshot.FinishedAt == nil {
		snapshot.FinishedAt = snapshot.UpdatedAt
	}
	return snapshot
}

func cloneCrawlProgress(snapshot *models.CrawlProgress) *models.CrawlProgress {
	if snapshot == nil {
		return nil
	}
	clone, ok := proto.Clone(snapshot).(*models.CrawlProgress)
	if !ok {
		return &models.CrawlProgress{}
	}
	return clone
}

func normalizeScoringProgress(snapshot *models.ScoringProgress) *models.ScoringProgress {
	if snapshot.Percent < 0 {
		snapshot.Percent = 0
	}
	if snapshot.Percent > 100 {
		snapshot.Percent = 100
	}
	if snapshot.UpdatedAt == nil {
		snapshot.UpdatedAt = timestampPtr(time.Now().UTC())
	}
	if snapshot.Status == "running" && snapshot.StartedAt == nil {
		snapshot.StartedAt = snapshot.UpdatedAt
	}
	if (snapshot.Status == "completed" || snapshot.Status == "failed") && snapshot.FinishedAt == nil {
		snapshot.FinishedAt = snapshot.UpdatedAt
	}
	return snapshot
}

func cloneScoringProgress(snapshot *models.ScoringProgress) *models.ScoringProgress {
	if snapshot == nil {
		return nil
	}
	clone, ok := proto.Clone(snapshot).(*models.ScoringProgress)
	if !ok {
		return &models.ScoringProgress{}
	}
	return clone
}

func timestampPtr(now time.Time) *timestamppb.Timestamp {
	return timestamppb.New(now)
}

// Queue depth response types
const (
	queueCrawlerTrigger             = "crawler_trigger"
	queueCrawlerYCombinator         = "crawler_ycombinator"
	queueCrawlerHackerNews          = "crawler_hackernews"
	queueCrawlerATSExtraction       = "crawler_ats_job_extraction"
	queueCrawlerLevelsfyi           = "crawler_levelsfyi"
	queueCrawler4DayWeek            = "crawler_4dayweek"
	queueCrawlerEnrichmentAts       = "crawler_enrichment_ats"
	queueEnrichmentHeuristicCareers = "enrichment_heuristic_careers"
	queueEnrichmentRetiringJobs     = "enrichment_retiring_jobs"
	queueJobScoring                 = "job_scoring"
)

type activityQueueDepth struct {
	CrawlerTrigger             int64 `json:"crawler_trigger"`
	CrawlerYCombinator         int64 `json:"crawler_ycombinator"`
	CrawlerHackerNews          int64 `json:"crawler_hackernews"`
	CrawlerATSExtraction       int64 `json:"crawler_ats_job_extraction"`
	CrawlerLevelsfyi           int64 `json:"crawler_levelsfyi"`
	Crawler4DayWeek            int64 `json:"crawler_4dayweek"`
	CrawlerEnrichmentAts       int64 `json:"crawler_enrichment_ats"`
	EnrichmentHeuristicCareers int64 `json:"enrichment_heuristic_careers"`
	EnrichmentRetiringJobs     int64 `json:"enrichment_retiring_jobs"`
	JobScoring                 int64 `json:"job_scoring"`
}

type activeWorkflowItem struct {
	WorkflowID string `json:"workflow_id"`
	Status     string `json:"status"`
	Message    string `json:"message"`
}

type activitySummaryResponse struct {
	IdentityID       string               `json:"identity_id"`
	ActiveWorkflows  []activeWorkflowItem `json:"active_workflows"`
	GlobalQueueDepth activityQueueDepth   `json:"global_queue_depth"`
}

func getQueueNames() map[string]string {
	return map[string]string{
		queueCrawlerTrigger:             os.Getenv("CRAWLER_TRIGGER_QUEUE_NAME"),
		queueCrawlerYCombinator:         os.Getenv("CRAWLER_YCOMBINATOR_QUEUE_NAME"),
		queueCrawlerHackerNews:          os.Getenv("CRAWLER_HACKERNEWS_QUEUE_NAME"),
		queueCrawlerATSExtraction:       os.Getenv("CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME"),
		queueCrawlerLevelsfyi:           os.Getenv("CRAWLER_LEVELSFYI_QUEUE_NAME"),
		queueCrawler4DayWeek:            os.Getenv("CRAWLER_4DAYWEEK_QUEUE_NAME"),
		queueCrawlerEnrichmentAts:       os.Getenv("CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME"),
		queueEnrichmentHeuristicCareers: os.Getenv("CRAWLER_ENRICHMENT_HEURISTIC_CAREERS_QUEUE_NAME"),
		queueEnrichmentRetiringJobs:     os.Getenv("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME"),
		queueJobScoring:                 os.Getenv("JOB_SCORING_QUEUE_NAME"),
	}
}

func applyQueueDefaults(queueNames map[string]string) map[string]string {
	defaults := map[string]string{
		queueCrawlerTrigger:             defaultCrawlerTriggerQueue,
		queueCrawlerYCombinator:         defaultCrawlerYCombinatorQueue,
		queueCrawlerHackerNews:          defaultCrawlerHackerNewsQueue,
		queueCrawlerATSExtraction:       defaultCrawlerATSExtractionQueue,
		queueCrawlerLevelsfyi:           defaultCrawlerLevelsfyiQueue,
		queueCrawler4DayWeek:            defaultCrawler4DayWeekQueue,
		queueCrawlerEnrichmentAts:       defaultCrawlerEnrichmentAtsQueue,
		queueEnrichmentHeuristicCareers: defaultEnrichmentHeuristicCareersQueue,
		queueEnrichmentRetiringJobs:     defaultEnrichmentRetiringJobsQueue,
		queueJobScoring:                 defaultJobScoringQueue,
	}
	for key, defaultValue := range defaults {
		if queueNames[key] == "" {
			queueNames[key] = defaultValue
		}
	}
	return queueNames
}

type queueDepthClient interface {
	LLen(ctx context.Context, key string) *redis.IntCmd
	ZCard(ctx context.Context, key string) *redis.IntCmd
}

func readQueueDepth(ctx context.Context, client queueDepthClient, queueKey, queueName string) (int64, error) {
	if queueKey == queueJobScoring || queueKey == queueCrawlerTrigger {
		return client.ZCard(ctx, queueName).Result()
	}
	return client.LLen(ctx, queueName).Result()
}

var getQueueDepths = func(queueNames map[string]string) map[string]int64 {
	queueNames = applyQueueDefaults(queueNames)
	depths := make(map[string]int64)
	redisClient := defaultRedisClient()

	for key, queueName := range queueNames {
		if queueName == "" {
			depths[key] = 0
			continue
		}
		depth, err := readQueueDepth(context.Background(), redisClient, key, queueName)
		if err != nil && err != redis.Nil {
			log.Printf("failed to get queue depth for %s: %v", queueName, err)
			depths[key] = 0
		} else {
			depths[key] = depth
		}
	}

	return depths
}

// SetQueueDepthsProvider allows tests to inject a mock queue depths provider
func SetQueueDepthsProvider(provider func(map[string]string) map[string]int64) {
	if provider == nil {
		return
	}
	getQueueDepths = provider
}

// PublishCrawlProgressForTests injects a crawl progress snapshot into hub state.
func PublishCrawlProgressForTests(snapshot *models.CrawlProgress) {
	crawlHub.publish(snapshot)
}

// ListCrawlSnapshotsForTests returns current snapshots, optionally filtered by identity.
func ListCrawlSnapshotsForTests(identityID string) []*models.CrawlProgress {
	return crawlHub.listSnapshots(identityID)
}

// TimestampPtrForTests keeps handlers tests stable while logic lives in domain.
func TimestampPtrForTests(now time.Time) *timestamppb.Timestamp {
	return timestampPtr(now)
}

// ResetCrawlStateForTests clears in-memory crawl hub state for deterministic tests.
func ResetCrawlStateForTests() {
	crawlHub.mu.Lock()
	defer crawlHub.mu.Unlock()
	crawlHub.snapshots = make(map[string]*models.CrawlProgress)
	crawlHub.latestStatsByWorkflow = make(map[string]lastRunWorkflowStatsItem)
	crawlHub.latestCompletedAt = nil
	for id, subscriber := range crawlHub.subscribers {
		delete(crawlHub.subscribers, id)
		close(subscriber.channel)
	}
	crawlHub.nextID = 0
}
