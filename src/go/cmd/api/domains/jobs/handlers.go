package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/validation"
	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	"github.com/fabrizio2210/cover_letter/src/go/internal/retirementqueue"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const defaultJobUpdateChannel = "job_update_channel"

const (
	defaultJobsPage     = 1
	defaultJobsPageSize = 25
	maxJobsPageSize     = 100
	defaultJobsSortBy   = "score"
	defaultJobsSortDir  = "desc"
)

type MongoClientIface interface {
	Database(name string) MongoDatabaseIface
}

type MongoDatabaseIface interface {
	Collection(name string) MongoCollectionIface
}

type MongoCollectionIface interface {
	Aggregate(ctx context.Context, pipeline interface{}) (MongoCursorIface, error)
	InsertOne(ctx context.Context, doc interface{}) (*mongo.InsertOneResult, error)
	FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface
	UpdateOne(ctx context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error)
	UpdateMany(ctx context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error)
	DeleteOne(ctx context.Context, filter interface{}) (*mongo.DeleteResult, error)
}

type MongoCursorIface interface {
	All(ctx context.Context, result interface{}) error
	Next(ctx context.Context) bool
	Decode(v interface{}) error
	Close(ctx context.Context) error
}

type MongoSingleResultIface interface {
	Decode(v interface{}) error
}

type jobUpdateSubscriber chan *models.JobUpdateEvent

type jobUpdateHub struct {
	mu          sync.RWMutex
	subscribers map[int]jobUpdateSubscriber
	nextID      int
	bridgeOnce  sync.Once
}

var jobUpdateHub_ = &jobUpdateHub{subscribers: make(map[int]jobUpdateSubscriber)}

var getMongoClient = func() MongoClientIface {
	return &realMongoClient{client: db.GetDB()}
}

var queuePush = func(ctx context.Context, queueName string, payload []byte) error {
	return defaultRedisClient().RPush(ctx, queueName, payload).Err()
}

var scoringQueuePush = func(ctx context.Context, queueName string, payload []byte) error {
	_, err := redisutil.EnqueueScoringMessage(ctx, defaultRedisClient(), queueName, payload)
	return err
}

var subscribeChannel = func(ctx context.Context, channelName string) (<-chan *redis.Message, func() error) {
	pubsub := defaultRedisClient().Subscribe(ctx, channelName)
	return pubsub.Channel(), pubsub.Close
}

// SetMongoClientProvider allows wrappers/tests to inject custom clients.
func SetMongoClientProvider(provider func() MongoClientIface) {
	if provider == nil {
		return
	}
	getMongoClient = provider
}

// SetQueuePushProvider allows wrappers/tests to inject queue behavior.
func SetQueuePushProvider(provider func(ctx context.Context, queueName string, payload []byte) error) {
	if provider == nil {
		return
	}
	queuePush = provider
	retirementCheckEnqueue = func(ctx context.Context, queueName string, jobID string, payload []byte, cooldown time.Duration) (retirementqueue.Result, error) {
		if err := provider(ctx, queueName, payload); err != nil {
			return retirementqueue.Result{}, err
		}
		return retirementqueue.Result{Enqueued: true}, nil
	}
}

// SetScoringQueuePushProvider allows wrappers/tests to inject scoring queue behavior.
func SetScoringQueuePushProvider(provider func(ctx context.Context, queueName string, payload []byte) error) {
	if provider == nil {
		return
	}
	scoringQueuePush = provider
}

// SetSubscribeChannelProvider allows wrappers/tests to inject pub/sub behavior.
func SetSubscribeChannelProvider(provider func(ctx context.Context, channelName string) (<-chan *redis.Message, func() error)) {
	if provider == nil {
		return
	}
	subscribeChannel = provider
}

func defaultRedisClient() *redis.Client {
	return redisutil.NewClient()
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

func (r *realMongoCollection) InsertOne(ctx context.Context, doc interface{}) (*mongo.InsertOneResult, error) {
	return r.col.InsertOne(ctx, doc)
}

func (r *realMongoCollection) FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface {
	return r.col.FindOne(ctx, filter)
}

func (r *realMongoCollection) UpdateOne(ctx context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error) {
	return r.col.UpdateOne(ctx, filter, update)
}

func (r *realMongoCollection) UpdateMany(ctx context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error) {
	return r.col.UpdateMany(ctx, filter, update)
}

func (r *realMongoCollection) DeleteOne(ctx context.Context, filter interface{}) (*mongo.DeleteResult, error) {
	return r.col.DeleteOne(ctx, filter)
}

type realMongoCursor struct{ cur *mongo.Cursor }

func (r *realMongoCursor) All(ctx context.Context, result interface{}) error {
	return r.cur.All(ctx, result)
}
func (r *realMongoCursor) Next(ctx context.Context) bool   { return r.cur.Next(ctx) }
func (r *realMongoCursor) Decode(v interface{}) error      { return r.cur.Decode(v) }
func (r *realMongoCursor) Close(ctx context.Context) error { return r.cur.Close(ctx) }

type timestampObject struct {
	Seconds int64 `bson:"seconds" json:"seconds"`
	Nanos   int32 `bson:"nanos" json:"nanos"`
}

func nowTimestampObject() timestampObject {
	now := time.Now().UTC()
	return timestampObject{Seconds: now.Unix(), Nanos: int32(now.Nanosecond())}
}

func normalizeObjectIDValue(value interface{}) (string, bool) {
	return jobfilter.NormalizeObjectIDValue(value)
}

func normalizeCompanyInfoMap(raw interface{}) (bson.M, bool) {
	return jobfilter.NormalizeCompanyInfoMap(raw)
}

func normalizeScoreDoc(score bson.M) {
	jobfilter.NormalizeScoreDoc(score)
}

func normalizeJobDoc(doc bson.M) bson.M {
	return jobfilter.NormalizeJobDoc(doc)
}

func jobPreferenceScoresCollection(c *gin.Context) (MongoCollectionIface, string) {
	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	dbName := db.GetDatabaseName("job-preference-scores", userIDStr)
	return client.Database(dbName).Collection("job-preference-scores"), dbName
}

func loadNormalizedScoreDocs(scoreCollection MongoCollectionIface, match bson.M) ([]bson.M, error) {
	pipeline := bson.A{}
	if len(match) > 0 {
		pipeline = append(pipeline, bson.M{"$match": match})
	}

	cursor, err := scoreCollection.Aggregate(context.Background(), pipeline)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(context.Background())

	scores := []bson.M{}
	for cursor.Next(context.Background()) {
		var score bson.M
		if err := cursor.Decode(&score); err != nil {
			return nil, err
		}
		normalizeScoreDoc(score)
		scores = append(scores, score)
	}

	if scores == nil {
		scores = []bson.M{}
	}

	return scores, nil
}

// GetJobPreferenceScores fetches score documents, optionally filtered by job_id and identity_id.
func GetJobPreferenceScores(c *gin.Context) {
	requestStart := time.Now()
	jobID := strings.TrimSpace(c.Query("job_id"))
	identityID := strings.TrimSpace(c.Query("identity_id"))

	match := bson.M{}
	if jobID != "" {
		if _, err := primitive.ObjectIDFromHex(jobID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid job_id"})
			return
		}
		match["job_id"] = jobID
	}
	if identityID != "" {
		if _, err := primitive.ObjectIDFromHex(identityID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid identity_id"})
			return
		}
		match["identity_id"] = identityID
	}

	scoreCollection, _ := jobPreferenceScoresCollection(c)
	scores, err := loadNormalizedScoreDocs(scoreCollection, match)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job preference scores"})
		return
	}

	preferenceEntries := 0
	for _, score := range scores {
		if prefs, ok := score["preference_scores"].([]bson.M); ok {
			preferenceEntries += len(prefs)
		}
	}
	log.Printf(
		"[jobs-perf] GET /api/job-preference-scores identity_id=%q job_id=%q scores=%d preference_entries=%d elapsed=%.2fms",
		identityID, jobID, len(scores), preferenceEntries, time.Since(requestStart).Seconds()*1000,
	)

	c.JSON(http.StatusOK, scores)
}

func jobsDescriptionChars(items []bson.M) int {
	total := 0
	for _, item := range items {
		total += len(stringValue(item["description"]))
	}
	return total
}

func collectionHasDocuments(collection MongoCollectionIface) bool {
	cursor, err := collection.Aggregate(context.Background(), bson.A{bson.M{"$limit": 1}})
	if err != nil {
		return false
	}
	defer cursor.Close(context.Background())
	return cursor.Next(context.Background())
}

func jobDescriptionsCollection() (MongoCollectionIface, MongoClientIface, string) {
	client := getMongoClient()
	dbName := db.GetDatabaseName("job-descriptions", "")
	jobDescriptions := client.Database(dbName).Collection("job-descriptions")
	return jobDescriptions, client, dbName
}

func identityBelongsToAuthenticatedUser(c *gin.Context, identityOID primitive.ObjectID) (bool, error) {
	userIDRaw, _ := c.Get("userId")
	userIDStr, _ := userIDRaw.(string)
	userIDStr = strings.TrimSpace(userIDStr)
	if userIDStr == "" {
		return false, nil
	}
	collection := getMongoClient().
		Database(db.GetDatabaseName("identities", userIDStr)).
		Collection("identities")
	var identity bson.M
	if err := collection.FindOne(context.Background(), bson.M{"_id": identityOID}).Decode(&identity); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

type jobDescriptionsQueryParams struct {
	Page              int
	PageSize          int
	IdentityID        string
	CompanyID         string
	Search            string
	ScoreThreshold    float64
	MinPreferencesMet int
	RemoteOnly        bool
	HideClosed        bool
	SortBy            string
	SortDir           string
}

type paginatedJobDescriptionsResponse struct {
	Items       []bson.M `json:"items"`
	Page        int      `json:"page"`
	PageSize    int      `json:"page_size"`
	TotalCount  int      `json:"total_count"`
	TotalPages  int      `json:"total_pages"`
	HasNextPage bool     `json:"has_next_page"`
	HasPrevPage bool     `json:"has_prev_page"`
}

func parseJobDescriptionsQuery(c *gin.Context) (jobDescriptionsQueryParams, error) {
	query := jobDescriptionsQueryParams{
		Page:       defaultJobsPage,
		PageSize:   defaultJobsPageSize,
		SortBy:     defaultJobsSortBy,
		SortDir:    defaultJobsSortDir,
		IdentityID: strings.TrimSpace(c.Query("identity_id")),
		CompanyID:  strings.TrimSpace(c.Query("company_id")),
		Search:     strings.TrimSpace(c.Query("search")),
	}

	if rawPage := strings.TrimSpace(c.Query("page")); rawPage != "" {
		parsedPage, err := strconv.Atoi(rawPage)
		if err != nil || parsedPage < 1 {
			return query, errors.New("Invalid page")
		}
		query.Page = parsedPage
	}

	if rawPageSize := strings.TrimSpace(c.Query("page_size")); rawPageSize != "" {
		parsedPageSize, err := strconv.Atoi(rawPageSize)
		if err != nil || parsedPageSize < 1 || parsedPageSize > maxJobsPageSize {
			return query, errors.New("Invalid page_size")
		}
		query.PageSize = parsedPageSize
	}

	if query.IdentityID != "" {
		if _, err := primitive.ObjectIDFromHex(query.IdentityID); err != nil {
			return query, errors.New("Invalid identity_id")
		}
	}

	if query.CompanyID != "" {
		if _, err := primitive.ObjectIDFromHex(query.CompanyID); err != nil {
			return query, errors.New("Invalid company_id")
		}
	}

	if rawThreshold := strings.TrimSpace(c.Query("score_threshold")); rawThreshold != "" {
		parsedThreshold, err := strconv.ParseFloat(rawThreshold, 64)
		if err != nil {
			return query, errors.New("Invalid score_threshold")
		}
		query.ScoreThreshold = parsedThreshold
	}

	if rawMinPreferencesMet := strings.TrimSpace(c.Query("min_preferences_met")); rawMinPreferencesMet != "" {
		parsedMinPreferencesMet, err := strconv.Atoi(rawMinPreferencesMet)
		if err != nil || parsedMinPreferencesMet < 0 {
			return query, errors.New("Invalid min_preferences_met")
		}
		query.MinPreferencesMet = parsedMinPreferencesMet
	}

	if rawRemoteOnly := strings.TrimSpace(c.Query("remote_only")); rawRemoteOnly != "" {
		parsedRemoteOnly, err := strconv.ParseBool(rawRemoteOnly)
		if err != nil {
			return query, errors.New("Invalid remote_only")
		}
		query.RemoteOnly = parsedRemoteOnly
	}

	if rawHideClosed := strings.TrimSpace(c.Query("hide_closed")); rawHideClosed != "" {
		parsedHideClosed, err := strconv.ParseBool(rawHideClosed)
		if err != nil {
			return query, errors.New("Invalid hide_closed")
		}
		query.HideClosed = parsedHideClosed
	}

	if rawSortBy := strings.TrimSpace(c.Query("sort_by")); rawSortBy != "" {
		switch rawSortBy {
		case "score", "created_at", "updated_at", "title", "company":
			query.SortBy = rawSortBy
		default:
			return query, errors.New("Invalid sort_by")
		}
	}

	if rawSortDir := strings.TrimSpace(c.Query("sort_dir")); rawSortDir != "" {
		switch rawSortDir {
		case "asc", "desc":
			query.SortDir = rawSortDir
		default:
			return query, errors.New("Invalid sort_dir")
		}
	}

	return query, nil
}

func loadScoreByJobID(client MongoClientIface, c *gin.Context, identityID string) (map[string]bson.M, error) {
	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	if strings.TrimSpace(userIDStr) == "" {
		return map[string]bson.M{}, nil
	}

	dbName := db.GetDatabaseName("job-preference-scores", userIDStr)
	scoreCollection := client.Database(dbName).Collection("job-preference-scores")

	pipeline := bson.A{}
	if identityID != "" {
		pipeline = append(pipeline, bson.M{"$match": bson.M{"identity_id": identityID}})
	}

	cursor, err := scoreCollection.Aggregate(context.Background(), pipeline)
	if err != nil {
		return nil, err
	}
	defer cursor.Close(context.Background())

	scores := []bson.M{}
	for cursor.Next(context.Background()) {
		var scoreDoc bson.M
		if err := cursor.Decode(&scoreDoc); err != nil {
			return nil, err
		}
		scores = append(scores, scoreDoc)
	}

	return jobfilter.BestScoresByJobID(scores, identityID), nil
}

func scoreWeightedValue(scoreDoc bson.M) float64 {
	return jobfilter.ScoreWeightedValue(scoreDoc)
}

func scorePreferencesMetCount(scoreDoc bson.M) int {
	return jobfilter.ScorePreferencesMetCount(scoreDoc)
}

func jobPassesSearch(job bson.M, searchLower string) bool {
	return jobfilter.PassesSearch(job, searchLower)
}

func locationIsRemote(location string) bool {
	return jobfilter.LocationIsRemote(location)
}

func jobIsClosed(job bson.M) bool {
	return jobfilter.IsClosed(job)
}

func stringValue(value interface{}) string {
	return jobfilter.StringValue(value)
}

func numericValue(value interface{}) float64 {
	return jobfilter.NumericValue(value)
}

func timestampSeconds(value interface{}) int64 {
	return jobfilter.TimestampSeconds(value)
}

func jobCompanyName(job bson.M) string {
	return jobfilter.CompanyName(job)
}

func jobMatchesIdentity(job bson.M, identityID string) bool {
	return jobfilter.MatchesIdentity(job, identityID)
}

func jobsSortLess(left, right bson.M, scoreByJobID map[string]bson.M, sortBy string, sortDir string) bool {
	return jobfilter.Less(left, right, scoreByJobID, sortBy, sortDir)
}

func isDefaultTopJobsQuery(query jobDescriptionsQueryParams) bool {
	return query.IdentityID != "" &&
		query.CompanyID == "" &&
		query.Search == "" &&
		query.ScoreThreshold == 0 &&
		query.MinPreferencesMet == 0 &&
		!query.RemoteOnly &&
		!query.HideClosed &&
		query.SortBy == defaultJobsSortBy &&
		query.SortDir == defaultJobsSortDir
}

func extractTopEntries(topDoc bson.M) ([]bson.M, bool) {
	raw, exists := topDoc["entries"]
	if !exists {
		return nil, false
	}
	switch v := raw.(type) {
	case bson.A:
		entries := make([]bson.M, 0, len(v))
		for _, item := range v {
			if entry, ok := item.(bson.M); ok {
				entries = append(entries, entry)
			}
		}
		return entries, true
	case []bson.M:
		return v, true
	case []interface{}:
		entries := make([]bson.M, 0, len(v))
		for _, item := range v {
			if entry, ok := item.(bson.M); ok {
				entries = append(entries, entry)
			}
		}
		return entries, true
	default:
		return nil, false
	}
}

func buildPaginatedJobsResponse(items []bson.M, totalCount int, page int, pageSize int) paginatedJobDescriptionsResponse {
	totalPages := 0
	if totalCount > 0 {
		totalPages = int(math.Ceil(float64(totalCount) / float64(pageSize)))
	}
	start := (page - 1) * pageSize
	if start > totalCount {
		start = totalCount
	}
	end := start + pageSize
	if end > totalCount {
		end = totalCount
	}
	pagedItems := []bson.M{}
	if start < end {
		pagedItems = items[start:end]
	}
	return paginatedJobDescriptionsResponse{
		Items:       pagedItems,
		Page:        page,
		PageSize:    pageSize,
		TotalCount:  totalCount,
		TotalPages:  totalPages,
		HasNextPage: totalPages > 0 && page < totalPages,
		HasPrevPage: totalPages > 0 && page > 1,
	}
}

// fetchTopJobsPaginated serves the default identity-scoped ranked feed from the
// materialized top-job-lists collection. found=false means the caller should
// fall back to the existing full query path (for example before backfill).
func fetchTopJobsPaginated(client MongoClientIface, c *gin.Context, query jobDescriptionsQueryParams) (paginatedJobDescriptionsResponse, bool, error) {
	fastStart := time.Now()
	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	if strings.TrimSpace(userIDStr) == "" {
		log.Printf("[jobs-perf] fast-path skipped identity_id=%q reason=missing_user_id", query.IdentityID)
		return paginatedJobDescriptionsResponse{}, false, nil
	}

	dbName := db.GetDatabaseName("job-preference-scores", userIDStr)
	topJobLists := client.Database(dbName).Collection("top-job-lists")
	result := topJobLists.FindOne(context.Background(), bson.M{"identity_id": query.IdentityID})
	if result == nil {
		log.Printf("[jobs-perf] fast-path miss identity_id=%q reason=no_findone_result elapsed=%.2fms", query.IdentityID, time.Since(fastStart).Seconds()*1000)
		return paginatedJobDescriptionsResponse{}, false, nil
	}

	var topDoc bson.M
	if err := result.Decode(&topDoc); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			log.Printf("[jobs-perf] fast-path miss identity_id=%q reason=list_document_missing elapsed=%.2fms", query.IdentityID, time.Since(fastStart).Seconds()*1000)
			return paginatedJobDescriptionsResponse{}, false, nil
		}
		return paginatedJobDescriptionsResponse{}, false, err
	}

	entries, hasEntries := extractTopEntries(topDoc)
	log.Printf(
		"[jobs-perf] fast-path top-list loaded identity_id=%q stored_entries=%d has_entries=%v version=%v lookup_elapsed=%.2fms",
		query.IdentityID, len(entries), hasEntries, topDoc["version"], time.Since(fastStart).Seconds()*1000,
	)
	if !hasEntries {
		log.Printf("[jobs-perf] fast-path miss identity_id=%q reason=list_document_legacy_without_entries elapsed=%.2fms", query.IdentityID, time.Since(fastStart).Seconds()*1000)
		return paginatedJobDescriptionsResponse{}, false, nil
	}
	if len(entries) == 0 {
		return buildPaginatedJobsResponse([]bson.M{}, 0, query.Page, query.PageSize), true, nil
	}

	ordered := []bson.M{}
	for _, entry := range entries {
		jobDoc, ok := entry["job"].(bson.M)
		if !ok {
			continue
		}
		item := bson.M{}
		for key, value := range jobDoc {
			item[key] = value
		}
		if scoreDoc, ok := entry["score"].(bson.M); ok {
			item["score"] = scoreDoc
		} else if scoreRaw, exists := entry["score"]; exists {
			item["score"] = scoreRaw
		}
		item = normalizeJobDoc(item)
		if jobIsClosed(item) {
			continue
		}
		ordered = append(ordered, item)
	}

	response := buildPaginatedJobsResponse(ordered, len(ordered), query.Page, query.PageSize)
	log.Printf(
		"[jobs-perf] fast-path done identity_id=%q page=%d page_size=%d visible_total=%d returned_items=%d description_chars=%d elapsed=%.2fms",
		query.IdentityID, query.Page, query.PageSize, len(ordered), len(response.Items), jobsDescriptionChars(response.Items), time.Since(fastStart).Seconds()*1000,
	)
	return response, true, nil
}

// GetJobDescriptions fetches paginated job descriptions and enriches them with company info.
func GetJobDescriptions(c *gin.Context) {
	requestStart := time.Now()
	query, err := parseJobDescriptionsQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	log.Printf(
		"[jobs-perf] GET /api/job-descriptions start identity_id=%q page=%d page_size=%d company_id=%q search=%q score_threshold=%v min_prefs=%d remote_only=%v hide_closed=%v sort=%s/%s default_fast_path=%v",
		query.IdentityID, query.Page, query.PageSize, query.CompanyID, query.Search,
		query.ScoreThreshold, query.MinPreferencesMet, query.RemoteOnly, query.HideClosed, query.SortBy, query.SortDir,
		isDefaultTopJobsQuery(query),
	)

	collection, client, _ := jobDescriptionsCollection()

	if isDefaultTopJobsQuery(query) {
		response, found, topErr := fetchTopJobsPaginated(client, c, query)
		if topErr == nil && found {
			log.Printf(
				"[jobs-perf] GET /api/job-descriptions served=fast-path identity_id=%q total_count=%d returned_items=%d total_elapsed=%.2fms",
				query.IdentityID, response.TotalCount, len(response.Items), time.Since(requestStart).Seconds()*1000,
			)
			c.JSON(http.StatusOK, response)
			return
		}
		if topErr != nil {
			log.Printf("[jobs-perf] fast-path failed identity_id=%q err=%v fallback=full-query", query.IdentityID, topErr)
		} else {
			log.Printf("[jobs-perf] fast-path unavailable identity_id=%q fallback=full-query", query.IdentityID)
		}
	}

	scoresLoadStart := time.Now()
	scoreByJobID, err := loadScoreByJobID(client, c, query.IdentityID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job scores"})
		return
	}
	log.Printf("[jobs-perf] slow-path scores loaded identity_id=%q score_job_ids=%d elapsed=%.2fms", query.IdentityID, len(scoreByJobID), time.Since(scoresLoadStart).Seconds()*1000)
	slowPathStart := time.Now()

	pipeline := bson.A{
		bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
		bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
	}

	cursor, err := collection.Aggregate(context.Background(), pipeline)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job descriptions"})
		return
	}
	defer cursor.Close(context.Background())

	jobs := []bson.M{}
	scannedJobs := 0
	for cursor.Next(context.Background()) {
		var doc bson.M
		if err := cursor.Decode(&doc); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode job descriptions"})
			return
		}

		scannedJobs++
		normalized := normalizeJobDoc(doc)

		scoreDoc := scoreByJobID[stringValue(normalized["id"])]
		filter := jobfilter.Filter{
			IdentityID:        query.IdentityID,
			CompanyID:         query.CompanyID,
			Search:            query.Search,
			ScoreThreshold:    query.ScoreThreshold,
			MinPreferencesMet: query.MinPreferencesMet,
			RemoteOnly:        query.RemoteOnly,
			HideClosed:        query.HideClosed,
		}
		if !jobfilter.Match(normalized, scoreDoc, filter) {
			continue
		}

		jobs = append(jobs, normalized)
	}

	jobfilter.Sort(jobs, scoreByJobID, query.SortBy, query.SortDir)

	totalCount := len(jobs)
	totalPages := 0
	if totalCount > 0 {
		totalPages = int(math.Ceil(float64(totalCount) / float64(query.PageSize)))
	}

	start := (query.Page - 1) * query.PageSize
	if start > totalCount {
		start = totalCount
	}
	end := start + query.PageSize
	if end > totalCount {
		end = totalCount
	}

	items := []bson.M{}
	if start < end {
		items = jobs[start:end]
	}
	for _, item := range items {
		if _, hasScore := item["score"]; hasScore {
			continue
		}
		if scoreDoc, ok := scoreByJobID[stringValue(item["id"])]; ok && scoreDoc != nil {
			item["score"] = scoreDoc
		}
	}

	response := paginatedJobDescriptionsResponse{
		Items:       items,
		Page:        query.Page,
		PageSize:    query.PageSize,
		TotalCount:  totalCount,
		TotalPages:  totalPages,
		HasNextPage: totalPages > 0 && query.Page < totalPages,
		HasPrevPage: totalPages > 0 && query.Page > 1,
	}

	log.Printf(
		"[jobs-perf] GET /api/job-descriptions served=full-query identity_id=%q scanned_jobs=%d matched_jobs=%d total_count=%d returned_items=%d description_chars=%d query_elapsed=%.2fms total_elapsed=%.2fms",
		query.IdentityID, scannedJobs, len(jobs), totalCount, len(items), jobsDescriptionChars(items),
		time.Since(slowPathStart).Seconds()*1000, time.Since(requestStart).Seconds()*1000,
	)

	c.JSON(http.StatusOK, response)
}

// GetJobDescription fetches one job description by ID.
func GetJobDescription(c *gin.Context) {
	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	collection, _, _ := jobDescriptionsCollection()
	pipeline := bson.A{
		bson.M{"$match": bson.M{"_id": objID}},
		bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
		bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
	}

	cursor, err := collection.Aggregate(context.Background(), pipeline)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch job description"})
		return
	}
	defer cursor.Close(context.Background())

	if !cursor.Next(context.Background()) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job description not found"})
		return
	}

	var doc bson.M
	if err := cursor.Decode(&doc); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode job description"})
		return
	}

	c.JSON(http.StatusOK, normalizeJobDoc(doc))
}

type createJobRequest struct {
	CompanyID     string `json:"company_id"`
	CompanyName   string `json:"company_name"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Location      string `json:"location"`
	Platform      string `json:"platform"`
	ExternalJobID string `json:"external_job_id"`
	SourceURL     string `json:"source_url"`
}

func resolveOrCreateCompanyID(client MongoClientIface, dbName string, companyID, companyName string) (*primitive.ObjectID, error) {
	if companyID != "" {
		parsed, err := primitive.ObjectIDFromHex(companyID)
		if err != nil {
			return nil, err
		}
		return &parsed, nil
	}

	if strings.TrimSpace(companyName) == "" {
		return nil, nil
	}

	companies := client.Database(dbName).Collection("companies")
	var existing bson.M
	err := companies.FindOne(context.Background(), bson.M{"name": companyName}).Decode(&existing)
	if err == nil {
		if id, ok := existing["_id"].(primitive.ObjectID); ok {
			return &id, nil
		}
	}

	insertDoc := bson.M{"name": companyName, "description": ""}
	insertRes, insertErr := companies.InsertOne(context.Background(), insertDoc)
	if insertErr != nil {
		return nil, insertErr
	}

	insertedID, ok := insertRes.InsertedID.(primitive.ObjectID)
	if !ok {
		return nil, nil
	}

	return &insertedID, nil
}

// CreateJobDescription creates a new job description.
func CreateJobDescription(c *gin.Context) {
	var req createJobRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if strings.TrimSpace(req.Title) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Title is required"})
		return
	}
	if err := validation.ValidateOptionalPublicURL(req.SourceURL); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid source_url"})
		return
	}
	req.SourceURL = strings.TrimSpace(req.SourceURL)

	collection, client, dbName := jobDescriptionsCollection()
	companyObjID, err := resolveOrCreateCompanyID(client, dbName, req.CompanyID, req.CompanyName)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid company_id"})
		return
	}

	now := nowTimestampObject()
	insertDoc := bson.M{
		"title":           req.Title,
		"description":     req.Description,
		"location":        req.Location,
		"platform":        req.Platform,
		"external_job_id": req.ExternalJobID,
		"source_url":      req.SourceURL,
		"created_at":      now,
		"updated_at":      now,
	}
	if companyObjID != nil {
		insertDoc["company"] = *companyObjID
	}

	result, err := collection.InsertOne(context.Background(), insertDoc)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create job description"})
		return
	}

	insertedID, ok := result.InsertedID.(primitive.ObjectID)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch created job description"})
		return
	}

	pipeline := bson.A{
		bson.M{"$match": bson.M{"_id": insertedID}},
		bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
		bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
	}
	cursor, err := collection.Aggregate(context.Background(), pipeline)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch created job description"})
		return
	}
	defer cursor.Close(context.Background())

	if !cursor.Next(context.Background()) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch created job description"})
		return
	}

	var doc bson.M
	if err := cursor.Decode(&doc); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode created job description"})
		return
	}

	c.JSON(http.StatusCreated, normalizeJobDoc(doc))
}

type updateJobRequest struct {
	CompanyID     string `json:"company_id"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Location      string `json:"location"`
	Platform      string `json:"platform"`
	ExternalJobID string `json:"external_job_id"`
	SourceURL     string `json:"source_url"`
}

// UpdateJobDescription updates an existing job description.
func UpdateJobDescription(c *gin.Context) {
	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	var req updateJobRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if err := validation.ValidateOptionalPublicURL(req.SourceURL); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid source_url"})
		return
	}
	req.SourceURL = strings.TrimSpace(req.SourceURL)

	collection, _, _ := jobDescriptionsCollection()
	updateSet := bson.M{
		"title":           req.Title,
		"description":     req.Description,
		"location":        req.Location,
		"platform":        req.Platform,
		"external_job_id": req.ExternalJobID,
		"source_url":      req.SourceURL,
		"updated_at":      nowTimestampObject(),
	}

	if req.CompanyID != "" {
		companyObjID, err := primitive.ObjectIDFromHex(req.CompanyID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid company_id"})
			return
		}
		updateSet["company"] = companyObjID
	}

	result, err := collection.UpdateOne(context.Background(), bson.M{"_id": objID}, bson.M{"$set": updateSet})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update job description"})
		return
	}
	if result.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job description not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Job description updated successfully"})
}

// DeleteJobDescription deletes a job description.
func DeleteJobDescription(c *gin.Context) {
	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	collection, client, _ := jobDescriptionsCollection()
	result, err := collection.DeleteOne(context.Background(), bson.M{"_id": objID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete job description"})
		return
	}
	if result.DeletedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job description not found"})
		return
	}

	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	if strings.TrimSpace(userIDStr) != "" && client != nil {
		topLists := client.Database(db.GetDatabaseName("top-job-lists", userIDStr)).Collection("top-job-lists")
		if _, err := topLists.UpdateMany(
			context.Background(),
			bson.M{"$or": bson.A{bson.M{"entries.job_id": id}, bson.M{"job_ids": id}}},
			bson.M{
				"$pull": bson.M{"entries": bson.M{"job_id": id}, "job_ids": id},
				"$inc":  bson.M{"version": 1},
			},
		); err != nil {
			log.Printf("DeleteJobDescription: failed to remove job %s from top lists: %v", id, err)
		}
	}

	c.JSON(http.StatusOK, gin.H{"message": "Job description deleted successfully"})
}

// CheckJobDescription enqueues a job for the enrichment_retiring_jobs workflow.
func CheckJobDescription(c *gin.Context) {
	type checkJobRequest struct {
		IdentityID string `json:"identity_id"`
	}

	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	var req checkJobRequest
	if c.Request != nil && c.Request.Body != nil {
		decodeErr := json.NewDecoder(c.Request.Body).Decode(&req)
		if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
			if middleware.RespondBindError(c, decodeErr) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
			return
		}
	}

	identityID := strings.TrimSpace(req.IdentityID)
	if identityID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Missing required field 'identity_id'"})
		return
	}
	identityOID, parseErr := primitive.ObjectIDFromHex(identityID)
	if parseErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid identity_id"})
		return
	}
	owned, ownershipErr := identityBelongsToAuthenticatedUser(c, identityOID)
	if ownershipErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to verify identity"})
		return
	}
	if !owned {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}

	collection, _, _ := jobDescriptionsCollection()
	var jobDoc bson.M
	if err := collection.FindOne(context.Background(), bson.M{"_id": objID}).Decode(&jobDoc); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job description not found"})
		return
	}

	userIDRaw, _ := c.Get("userId")
	userIDStr, _ := userIDRaw.(string)

	reservation, guardErr := reserveJobAction(
		c.Request.Context(),
		retirementCheckRateKeyPrefix,
		userIDStr,
		resolveRetirementCheckRateLimitPerHour(),
		0,
	)
	if guardErr != nil {
		log.Printf("retirement check rate limit error (failing open): %v", guardErr)
	} else if !reservation.Allowed {
		respondJobRateLimited(c, "Retirement check rate limit exceeded", reservation.RetryAfter)
		return
	}

	queueName := os.Getenv("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME")
	if queueName == "" {
		queueName = "enrichment_retiring_jobs_queue"
	}

	payloadBytes, err := json.Marshal(map[string]string{"job_id": id, "user_id": userIDStr, "identity_id": identityID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create payload"})
		return
	}

	if _, err := retirementCheckEnqueue(
		context.Background(),
		queueName,
		id,
		payloadBytes,
		resolveRetirementCheckCooldown(),
	); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to queue check"})
		return
	}

	c.JSON(http.StatusAccepted, gin.H{"message": "Check queued successfully"})
}

// ScoreJobDescription enqueues a job for scoring.
func ScoreJobDescription(c *gin.Context) {
	type scoreJobRequest struct {
		IdentityID string `json:"identity_id"`
	}

	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	var req scoreJobRequest
	if c.Request != nil && c.Request.Body != nil {
		decodeErr := json.NewDecoder(c.Request.Body).Decode(&req)
		if decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
			if middleware.RespondBindError(c, decodeErr) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
			return
		}
	}

	identityID := strings.TrimSpace(req.IdentityID)
	if identityID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Missing required field 'identity_id'"})
		return
	}
	identityOID, parseErr := primitive.ObjectIDFromHex(identityID)
	if parseErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid identity_id"})
		return
	}
	owned, ownershipErr := identityBelongsToAuthenticatedUser(c, identityOID)
	if ownershipErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to verify identity"})
		return
	}
	if !owned {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}

	collection, _, _ := jobDescriptionsCollection()
	var jobDoc bson.M
	if err := collection.FindOne(context.Background(), bson.M{"_id": objID}).Decode(&jobDoc); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Job description not found"})
		return
	}

	userIDRaw, _ := c.Get("userId")
	userIDStr, _ := userIDRaw.(string)

	reservation, guardErr := reserveJobAction(
		c.Request.Context(),
		scoringRateKeyPrefix,
		userIDStr,
		resolveScoringRateLimitPerHour(),
		resolveScoringRateLimitPerDay(),
	)
	if guardErr != nil {
		log.Printf("scoring rate limit error (failing open): %v", guardErr)
	} else if !reservation.Allowed {
		respondJobRateLimited(c, "Scoring rate limit exceeded", reservation.RetryAfter)
		return
	}

	queueName := os.Getenv("JOB_SCORING_QUEUE_NAME")
	if queueName == "" {
		queueName = "job_scoring_queue"
	}

	payload := map[string]string{"job_id": id, "user_id": userIDStr, "identity_id": identityID}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create payload"})
		return
	}

	if err := scoringQueuePush(context.Background(), queueName, payloadBytes); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to queue scoring"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Scoring queued successfully"})
}

// StreamJobUpdates streams job update events as server-sent events to the client.
func StreamJobUpdates(c *gin.Context) {
	ensureJobUpdateBridge()
	middleware.PrepareSSE(c)

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	subscriberID, subscriber := jobUpdateHub_.subscribe()
	defer jobUpdateHub_.unsubscribe(subscriberID)

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-subscriber:
			if !ok {
				return
			}
			payload, err := json.Marshal(event)
			if err != nil {
				continue
			}
			if _, err := c.Writer.Write([]byte("event: job-update\n")); err != nil {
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

func decodeJobUpdateEvent(payload []byte) (*models.JobUpdateEvent, error) {
	event := &models.JobUpdateEvent{}
	if err := protojson.Unmarshal(payload, event); err == nil {
		return event, nil
	}

	event = &models.JobUpdateEvent{}
	if err := json.Unmarshal(payload, event); err != nil {
		return nil, err
	}
	return event, nil
}

func ensureJobUpdateBridge() {
	jobUpdateHub_.bridgeOnce.Do(func() {
		go func() {
			for {
				channelName := os.Getenv("JOB_UPDATE_CHANNEL_NAME")
				if channelName == "" {
					channelName = defaultJobUpdateChannel
				}

				channel, closeFn := subscribeChannel(context.Background(), channelName)
				for message := range channel {
					event, err := decodeJobUpdateEvent([]byte(message.Payload))
					if err != nil {
						log.Printf("failed to decode job update event: %v", err)
						continue
					}
					jobUpdateHub_.publish(event)
				}

				if closeFn != nil {
					if err := closeFn(); err != nil && err != redis.Nil {
						log.Printf("failed to close job update subscription: %v", err)
					}
				}
				time.Sleep(500 * time.Millisecond)
			}
		}()
	})
}

func (h *jobUpdateHub) publish(event *models.JobUpdateEvent) {
	cloned := cloneJobUpdateEvent(event)

	h.mu.RLock()
	subscribers := make([]jobUpdateSubscriber, 0, len(h.subscribers))
	for _, subscriber := range h.subscribers {
		subscribers = append(subscribers, subscriber)
	}
	h.mu.RUnlock()

	for _, subscriber := range subscribers {
		broadcast := cloneJobUpdateEvent(cloned)
		select {
		case subscriber <- broadcast:
		default:
		}
	}
}

func (h *jobUpdateHub) subscribe() (int, jobUpdateSubscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	channel := make(jobUpdateSubscriber, 16)
	h.subscribers[id] = channel
	return id, channel
}

func (h *jobUpdateHub) unsubscribe(id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if subscriber, ok := h.subscribers[id]; ok {
		delete(h.subscribers, id)
		close(subscriber)
	}
}

func cloneJobUpdateEvent(event *models.JobUpdateEvent) *models.JobUpdateEvent {
	if event == nil {
		return nil
	}
	cloned, ok := proto.Clone(event).(*models.JobUpdateEvent)
	if !ok {
		return &models.JobUpdateEvent{}
	}
	return cloned
}

// PublishJobUpdateForTests injects a synthetic event into the in-memory hub.
func PublishJobUpdateForTests(event *models.JobUpdateEvent) {
	jobUpdateHub_.publish(event)
}

// ResetJobUpdateStateForTests clears subscribers and state for deterministic tests.
func ResetJobUpdateStateForTests() {
	jobUpdateHub_.mu.Lock()
	defer jobUpdateHub_.mu.Unlock()
	for id, subscriber := range jobUpdateHub_.subscribers {
		delete(jobUpdateHub_.subscribers, id)
		close(subscriber)
	}
	jobUpdateHub_.nextID = 0
}
