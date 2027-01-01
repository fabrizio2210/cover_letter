package identities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

// Mongo abstractions are local to this domain so handlers can delegate here
// while still injecting fakes from tests through SetMongoClientProvider.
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
	DeleteOne(ctx context.Context, filter interface{}) (*mongo.DeleteResult, error)
	CountDocuments(ctx context.Context, filter interface{}) (int64, error)
}

type MongoCursorIface interface {
	Next(ctx context.Context) bool
	Decode(v interface{}) error
	Close(ctx context.Context) error
}

type MongoSingleResultIface interface {
	Decode(v interface{}) error
}

var getMongoClient = func() MongoClientIface {
	return &realMongoClient{client: db.GetDB()}
}

// SetMongoClientProvider allows wrapper packages/tests to provide a custom client.
func SetMongoClientProvider(provider func() MongoClientIface) {
	if provider == nil {
		return
	}
	getMongoClient = provider
}

// deleteAlertsForIdentity is wired by main to the alerts domain. Keeping it as
// a hook avoids coupling identities tests to the alerts persistence layer.
var deleteAlertsForIdentity = func(ctx context.Context, userID string, identityID string) error {
	return nil
}

// SetAlertCleanup registers the hook invoked when an identity is deleted.
func SetAlertCleanup(fn func(ctx context.Context, userID string, identityID string) error) {
	if fn != nil {
		deleteAlertsForIdentity = fn
	}
}

var scoringQueuePush = func(ctx context.Context, queueName string, payload []byte) error {
	_, err := redisutil.EnqueueScoringMessage(ctx, defaultRedisClient(), queueName, payload)
	return err
}

// SetScoringQueuePushProvider allows wrappers/tests to inject scoring queue behaviour.
func SetScoringQueuePushProvider(provider func(ctx context.Context, queueName string, payload []byte) error) {
	if provider == nil {
		return
	}
	scoringQueuePush = provider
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

func (r *realMongoCollection) DeleteOne(ctx context.Context, filter interface{}) (*mongo.DeleteResult, error) {
	return r.col.DeleteOne(ctx, filter)
}

func (r *realMongoCollection) CountDocuments(ctx context.Context, filter interface{}) (int64, error) {
	return r.col.CountDocuments(ctx, filter)
}

type realMongoCursor struct{ cur *mongo.Cursor }

func (r *realMongoCursor) Next(ctx context.Context) bool   { return r.cur.Next(ctx) }
func (r *realMongoCursor) Decode(v interface{}) error      { return r.cur.Decode(v) }
func (r *realMongoCursor) Close(ctx context.Context) error { return r.cur.Close(ctx) }

type createIdentityRequest struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	Roles                 []string `json:"roles"`
	ScheduledCrawlEnabled *bool    `json:"scheduled_crawl_enabled"`
}

// CreateIdentity creates a new identity from a strict whitelist of fields.
func CreateIdentity(c *gin.Context) {
	var req createIdentityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	name, err := validateIdentityName(req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := validateIdentityDescription(req.Description); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	roles, err := normalizeIdentityRoles(req.Roles)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	identity := models.Identity{
		Name:        name,
		Description: req.Description,
		Roles:       roles,
	}
	if req.ScheduledCrawlEnabled != nil {
		enabled := *req.ScheduledCrawlEnabled
		identity.ScheduledCrawlEnabled = &enabled
	}

	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	dbName := db.GetDatabaseName("identities", userIDStr)
	collection := client.Database(dbName).Collection("identities")

	unlock := lockIdentityCreate(userIDStr)
	defer unlock()

	limit := resolveMaxIdentitiesPerUser()
	count, err := collection.CountDocuments(context.Background(), bson.M{})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to count identities"})
		return
	}
	if count >= int64(limit) {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("Maximum of %d identities reached", limit)})
		return
	}

	result, err := collection.InsertOne(context.Background(), &identity)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create identity"})
		return
	}

	var created bson.M
	if err := collection.FindOne(context.Background(), bson.M{"_id": result.InsertedID}).Decode(&created); err != nil {
		if oid, ok := result.InsertedID.(primitive.ObjectID); ok {
			c.JSON(http.StatusCreated, gin.H{"_id": oid.Hex()})
			return
		}
		c.JSON(http.StatusCreated, gin.H{"insertedId": result.InsertedID})
		return
	}
	if idVal, ok := created["_id"].(primitive.ObjectID); ok {
		created["_id"] = idVal.Hex()
	}
	c.JSON(http.StatusCreated, created)
}

// GetIdentities fetches all identities from the database.
func GetIdentities(c *gin.Context) {
	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	dbName := db.GetDatabaseName("identities", userIDStr)
	collection := client.Database(dbName).Collection("identities")

	cursor, err := collection.Aggregate(context.Background(), mongo.Pipeline{})
	if err != nil {
		log.Printf("Error aggregating identities: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch identities"})
		return
	}
	defer cursor.Close(context.Background())

	var docs []bson.M
	for cursor.Next(context.Background()) {
		var d bson.M
		if err := cursor.Decode(&d); err != nil {
			log.Printf("Error decoding identity document: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode identities"})
			return
		}
		if idVal, ok := d["_id"].(primitive.ObjectID); ok {
			d["id"] = idVal.Hex()
		} else if idStr, ok := d["_id"].(string); ok {
			d["id"] = idStr
		}
		delete(d, "_id")
		delete(d, "field_id")
		delete(d, "field")
		delete(d, "fieldInfo")
		delete(d, "field_info")
		docs = append(docs, d)
	}
	if docs == nil {
		docs = []bson.M{}
	}
	c.JSON(http.StatusOK, docs)
}

// DeleteIdentity deletes an identity by its ID.
func DeleteIdentity(c *gin.Context) {
	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	dbName := db.GetDatabaseName("identities", userIDStr)
	collection := client.Database(dbName).Collection("identities")

	result, err := collection.DeleteOne(context.Background(), bson.M{"_id": objID})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete identity"})
		return
	}
	if result.DeletedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}
	topLists := client.Database(db.GetDatabaseName("top-job-lists", userIDStr)).Collection("top-job-lists")
	if _, err := topLists.DeleteOne(context.Background(), bson.M{"identity_id": id}); err != nil {
		log.Printf("DeleteIdentity: failed to delete top job list for identity %s: %v", id, err)
	}
	if err := deleteAlertsForIdentity(context.Background(), userIDStr, id); err != nil {
		log.Printf("DeleteIdentity: failed to delete job alerts for identity %s: %v", id, err)
	}
	c.JSON(http.StatusOK, gin.H{"message": "Identity deleted successfully"})
}

// UpdateIdentityGeneric updates identity using arbitrary update map.
func UpdateIdentityGeneric(c *gin.Context, update bson.M) {
	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	dbName := db.GetDatabaseName("identities", userIDStr)
	collection := client.Database(dbName).Collection("identities")

	result, err := collection.UpdateOne(context.Background(), bson.M{"_id": objID}, bson.M{"$set": update})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update identity"})
		return
	}
	if result.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}
	if result.ModifiedCount == 0 {
		c.JSON(http.StatusOK, gin.H{"message": "Identity found; no changes made"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Identity updated successfully"})
}

// UpdateIdentityDescription wrapper.
func UpdateIdentityDescription(c *gin.Context) {
	var req struct {
		Description string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if err := validateIdentityDescription(req.Description); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	UpdateIdentityGeneric(c, bson.M{"description": req.Description})
}

// UpdateIdentityName wrapper.
func UpdateIdentityName(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	name, err := validateIdentityName(req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	UpdateIdentityGeneric(c, bson.M{"name": name})
}

// UpdateIdentityRoles wrapper.
func UpdateIdentityRoles(c *gin.Context) {
	var req struct {
		Roles []string `json:"roles"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if req.Roles == nil {
		req.Roles = []string{}
	}
	roles, err := normalizeIdentityRoles(req.Roles)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	UpdateIdentityGeneric(c, bson.M{"roles": roles})
}

// UpdateIdentityScheduledCrawl updates the optional per-identity scheduler override.
func UpdateIdentityScheduledCrawl(c *gin.Context) {
	var req struct {
		ScheduledCrawlEnabled *bool `json:"scheduled_crawl_enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ScheduledCrawlEnabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}
	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	collection := getMongoClient().
		Database(db.GetDatabaseName("identities", userIDStr)).
		Collection("identities")

	result, err := collection.UpdateOne(
		context.Background(),
		bson.M{"_id": objID},
		bson.M{"$set": bson.M{"scheduled_crawl_enabled": *req.ScheduledCrawlEnabled}},
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update identity"})
		return
	}
	if result.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Identity updated successfully"})
}

func preferenceEntryIsStale(entry bson.M, newPrefMap map[string]identityPreference) bool {
	prefKey, _ := entry["preference_key"].(string)
	if prefKey == "" {
		return false
	}
	newPref, exists := newPrefMap[prefKey]
	if !exists {
		return false
	}
	storedGuidance, _ := entry["preference_guidance"].(string)
	return storedGuidance != newPref.Guidance
}

func scoreDocNeedsPreferenceRescore(scoreDoc bson.M, newPrefMap map[string]identityPreference) bool {
	rawEntries, _ := scoreDoc["preference_scores"].(bson.A)
	for _, item := range rawEntries {
		entry, ok := item.(bson.M)
		if !ok {
			continue
		}
		if preferenceEntryIsStale(entry, newPrefMap) {
			return true
		}
	}
	return false
}

// UpdateIdentityPreferences replaces the identity preference list and propagates
// scoring lifecycle changes to job-preference-scores documents.
func UpdateIdentityPreferences(c *gin.Context) {
	var req struct {
		Preferences []identityPreference `json:"preferences"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	normalized, err := normalizeIdentityPreferences(req.Preferences)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	newPrefs := make([]bson.M, 0, len(normalized))
	newPrefMap := make(map[string]identityPreference, len(normalized))
	for _, p := range normalized {
		newPrefs = append(newPrefs, bson.M{
			"key":      p.Key,
			"weight":   p.Weight,
			"enabled":  p.Enabled,
			"guidance": p.Guidance,
		})
		newPrefMap[p.Key] = p
	}

	id := c.Param("id")
	objID, err := primitive.ObjectIDFromHex(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}

	userID, _ := c.Get("userId")
	userIDStr, _ := userID.(string)
	client := getMongoClient()
	identDbName := db.GetDatabaseName("identities", userIDStr)
	identCollection := client.Database(identDbName).Collection("identities")

	// Step 2: verify the identity exists before touching score documents.
	var oldDoc bson.M
	fetchErr := identCollection.FindOne(context.Background(), bson.M{"_id": objID}).Decode(&oldDoc)
	if fetchErr != nil && !errors.Is(fetchErr, mongo.ErrNoDocuments) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch identity"})
		return
	}

	scoreDbName := db.GetDatabaseName("job-preference-scores", userIDStr)
	scoreCollection := client.Database(scoreDbName).Collection("job-preference-scores")
	pipeline := bson.A{bson.M{"$match": bson.M{"identity_id": id}}}

	// Step 3: count score documents whose embedded guidance is stale so the
	// rescore throttle can reserve a bounded budget before any mutations.
	staleDocCount := 0
	if fetchErr == nil && len(newPrefMap) > 0 {
		scanCursor, scanErr := scoreCollection.Aggregate(context.Background(), pipeline)
		if scanErr != nil {
			log.Printf("UpdateIdentityPreferences: aggregate score docs error: %v", scanErr)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load score documents"})
			return
		}
		for scanCursor.Next(context.Background()) {
			var scoreDoc bson.M
			if decodeErr := scanCursor.Decode(&scoreDoc); decodeErr != nil {
				log.Printf("UpdateIdentityPreferences: decode score doc error: %v", decodeErr)
				_ = scanCursor.Close(context.Background())
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode score document"})
				return
			}
			if scoreDocNeedsPreferenceRescore(scoreDoc, newPrefMap) {
				staleDocCount++
			}
		}
		if closeErr := scanCursor.Close(context.Background()); closeErr != nil {
			log.Printf("UpdateIdentityPreferences: close score scan cursor error: %v", closeErr)
		}
	}

	// Step 4: reserve rescore budget for guidance-stale documents.
	rescoreBudget := 0
	if staleDocCount > 0 {
		perUpdateLimit := resolveMaxPreferenceRescoreJobsPerUpdate()
		requestedJobs := staleDocCount
		if requestedJobs > perUpdateLimit {
			requestedJobs = perUpdateLimit
		}
		cooldown := time.Duration(resolvePreferenceRescoreCooldownSeconds()) * time.Second
		hourlyLimit := resolveMaxPreferenceRescoreJobsPerHour()
		reservation, reserveErr := reservePreferenceRescore(
			context.Background(),
			id,
			requestedJobs,
			cooldown,
			hourlyLimit,
		)
		if reserveErr != nil {
			log.Printf("UpdateIdentityPreferences: rescore throttle error (failing open): %v", reserveErr)
			rescoreBudget = requestedJobs
		} else if !reservation.Allowed {
			retryAfter := reservation.RetryAfter
			if retryAfter <= 0 {
				retryAfter = cooldown
			}
			retrySeconds := int((retryAfter + time.Second - 1) / time.Second)
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(retrySeconds))
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error":               "Preference rescoring is temporarily rate limited",
				"retry_after_seconds": retrySeconds,
			})
			return
		} else {
			rescoreBudget = reservation.AllowedJobs
			if rescoreBudget > requestedJobs {
				rescoreBudget = requestedJobs
			}
			if rescoreBudget <= 0 {
				rescoreBudget = requestedJobs
			}
		}
	}

	// Step 5: persist new preferences.
	updateResult, err := identCollection.UpdateOne(
		context.Background(),
		bson.M{"_id": objID},
		bson.M{"$set": bson.M{"preferences": newPrefs}},
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update identity"})
		return
	}
	if updateResult.MatchedCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Identity not found"})
		return
	}

	// Step 6 + 7: mutate each score doc, then enqueue re-score if needed.
	queueName := os.Getenv("JOB_SCORING_QUEUE_NAME")
	if queueName == "" {
		queueName = "job_scoring_queue"
	}

	cursor, err := scoreCollection.Aggregate(context.Background(), pipeline)
	if err != nil {
		log.Printf("UpdateIdentityPreferences: aggregate score docs error: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load score documents"})
		return
	}
	defer cursor.Close(context.Background())

	for cursor.Next(context.Background()) {
		var scoreDoc bson.M
		if err := cursor.Decode(&scoreDoc); err != nil {
			log.Printf("UpdateIdentityPreferences: decode score doc error: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to decode score document"})
			return
		}

		docID, _ := scoreDoc["_id"].(primitive.ObjectID)
		docNeedsRescore := scoreDocNeedsPreferenceRescore(scoreDoc, newPrefMap)
		if docNeedsRescore {
			if rescoreBudget <= 0 {
				// Leave this document untouched so a later update resumes from
				// the same stale guidance snapshot without losing state.
				continue
			}
			rescoreBudget--
		}

		// Rebuild preference_scores slice.
		var rawEntries bson.A
		if v, ok := scoreDoc["preference_scores"]; ok {
			rawEntries, _ = v.(bson.A)
		}

		var newEntries bson.A
		var weightedSum, weightSum float64
		for _, item := range rawEntries {
			entry, ok := item.(bson.M)
			if !ok {
				continue
			}
			prefKey, _ := entry["preference_key"].(string)
			newPref, exists := newPrefMap[prefKey]
			if !exists {
				continue
			}
			if preferenceEntryIsStale(entry, newPrefMap) {
				continue
			}
			entry["preference_weight"] = newPref.Weight
			newEntries = append(newEntries, entry)

			scoreAvailable := true
			if rawAvailable, exists := entry["score_available"]; exists {
				if available, ok := rawAvailable.(bool); ok {
					scoreAvailable = available
				}
			}
			if !scoreAvailable {
				continue
			}

			var score float64
			switch scoreRaw := entry["score"].(type) {
			case int32:
				score = float64(scoreRaw)
			case int64:
				score = float64(scoreRaw)
			case int:
				score = float64(scoreRaw)
			case float64:
				score = scoreRaw
			}

			var weight float64
			switch weightRaw := entry["preference_weight"].(type) {
			case float64:
				weight = weightRaw
			case int32:
				weight = float64(weightRaw)
			case int64:
				weight = float64(weightRaw)
			case int:
				weight = float64(weightRaw)
			}

			weightedSum += score * weight
			weightSum += weight
		}

		var ws float64
		weightedScoreAvailable := false
		if weightSum > 0 {
			ws = weightedSum / weightSum
			weightedScoreAvailable = true
		}

		setDoc := bson.M{
			"preference_scores":        newEntries,
			"weighted_score":           ws,
			"weighted_score_available": weightedScoreAvailable,
		}
		if len(newEntries) == 0 {
			setDoc["scoring_status"] = "skipped"
			setDoc["weighted_score_available"] = false
		}

		scoreFilter := bson.M{"_id": docID}
		if _, err := scoreCollection.UpdateOne(context.Background(), scoreFilter, bson.M{"$set": setDoc}); err != nil {
			log.Printf("UpdateIdentityPreferences: update score doc error: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update score document"})
			return
		}

		// Step 7: enqueue re-score for guidance-changed preferences.
		if docNeedsRescore {
			jobID, _ := scoreDoc["job_id"].(string)
			log.Printf("UpdateIdentityPreferences: enqueue scoring requested for job_id=%s identity_id=%s queue=%s", jobID, id, queueName)
			payload := map[string]string{
				"job_id":      jobID,
				"user_id":     userIDStr,
				"identity_id": id,
			}
			payloadBytes, err := json.Marshal(payload)
			if err != nil {
				log.Printf("UpdateIdentityPreferences: marshal queue payload error: %v", err)
				continue
			}
			if err := scoringQueuePush(context.Background(), queueName, payloadBytes); err != nil {
				log.Printf("UpdateIdentityPreferences: queue push error: %v", err)
			} else {
				log.Printf("UpdateIdentityPreferences: enqueue scoring succeeded for job_id=%s identity_id=%s queue=%s", jobID, id, queueName)
			}
		}
	}

	if err := refreshIdentityTopJobList(client, userIDStr, id); err != nil {
		log.Printf("UpdateIdentityPreferences: failed to refresh top job list for identity %s: %v", id, err)
	}

	c.JSON(http.StatusOK, gin.H{"message": "Identity updated successfully"})
}

func resolveTopJobsLimit() int {
	raw := strings.TrimSpace(os.Getenv("TOP_JOBS_LIMIT"))
	if raw == "" {
		return 100
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 100
	}
	return value
}

func topListPreferencesMetCount(scoreDoc bson.M) int {
	switch prefs := scoreDoc["preference_scores"].(type) {
	case bson.A:
		count := 0
		for _, item := range prefs {
			entry, ok := item.(bson.M)
			if !ok {
				continue
			}
			if available, ok := entry["score_available"].(bool); ok && !available {
				continue
			}
			count++
		}
		return count
	case []bson.M:
		count := 0
		for _, entry := range prefs {
			if available, ok := entry["score_available"].(bool); ok && !available {
				continue
			}
			count++
		}
		return count
	default:
		return 0
	}
}

func topListNumeric(value interface{}) float64 {
	switch v := value.(type) {
	case int:
		return float64(v)
	case int32:
		return float64(v)
	case int64:
		return float64(v)
	case float32:
		return float64(v)
	case float64:
		return v
	default:
		return 0
	}
}

func topListTimestampSeconds(value interface{}) int64 {
	switch v := value.(type) {
	case bson.M:
		return int64(topListNumeric(v["seconds"]))
	case map[string]interface{}:
		return int64(topListNumeric(v["seconds"]))
	case int64:
		return v
	case int32:
		return int64(v)
	case int:
		return int64(v)
	default:
		return 0
	}
}

func topListIDString(value interface{}) string {
	switch v := value.(type) {
	case primitive.ObjectID:
		return v.Hex()
	case string:
		return v
	default:
		return ""
	}
}

func topListNormalizeCompanySnapshot(raw interface{}) bson.M {
	company, ok := raw.(bson.M)
	if !ok {
		return nil
	}
	normalized := bson.M{}
	for key, value := range company {
		switch key {
		case "_id":
			if id := topListIDString(value); id != "" {
				normalized["id"] = id
			}
		case "field_id", "field", "fieldInfo", "field_info":
			continue
		default:
			normalized[key] = value
		}
	}
	return normalized
}

func topListNormalizeJobSnapshot(jobDoc bson.M) bson.M {
	normalized := bson.M{}
	for key, value := range jobDoc {
		switch key {
		case "_id":
			normalized["id"] = topListIDString(value)
		case "company", "company_id":
			if id := topListIDString(value); id != "" {
				normalized["company_id"] = id
			}
		case "companyInfo", "company_info":
			if company := topListNormalizeCompanySnapshot(value); company != nil {
				normalized["company_info"] = company
			}
		default:
			normalized[key] = value
		}
	}
	return normalized
}

func topListNormalizeScoreSnapshot(scoreDoc bson.M) bson.M {
	normalized := bson.M{}
	for key, value := range scoreDoc {
		switch key {
		case "_id":
			normalized["id"] = topListIDString(value)
		case "job_id", "identity_id":
			normalized[key] = topListIDString(value)
		default:
			normalized[key] = value
		}
	}
	if _, ok := normalized["preference_scores"]; !ok {
		normalized["preference_scores"] = bson.A{}
	}
	return normalized
}

func refreshIdentityTopJobList(client MongoClientIface, userID string, identityID string) error {
	if strings.TrimSpace(identityID) == "" {
		return nil
	}
	dbName := db.GetDatabaseName("job-preference-scores", userID)
	scoreCollection := client.Database(dbName).Collection("job-preference-scores")
	topListsCollection := client.Database(dbName).Collection("top-job-lists")
	jobCollection := client.Database(db.GetDatabaseName("job-descriptions", "")).Collection("job-descriptions")

	// Load existing top list for optimistic concurrency versioning.
	existingTopList := bson.M{}
	existingFound := false
	result := topListsCollection.FindOne(context.Background(), bson.M{"identity_id": identityID})
	if result != nil {
		if err := result.Decode(&existingTopList); err == nil {
			existingFound = true
		} else if !errors.Is(err, mongo.ErrNoDocuments) {
			return err
		}
	}

	// Load eligible score docs for this identity.
	scoreCursor, err := scoreCollection.Aggregate(context.Background(), bson.A{
		bson.M{"$match": bson.M{"identity_id": identityID}},
	})
	if err != nil {
		return err
	}
	defer scoreCursor.Close(context.Background())

	eligible := []bson.M{}
	jobIDs := []string{}
	seenJobIDs := map[string]bool{}
	for scoreCursor.Next(context.Background()) {
		var scoreDoc bson.M
		if err := scoreCursor.Decode(&scoreDoc); err != nil {
			return err
		}
		if stringValue(scoreDoc["identity_id"]) != identityID {
			continue
		}
		if stringValue(scoreDoc["scoring_status"]) != "scored" {
			continue
		}
		available, _ := scoreDoc["weighted_score_available"].(bool)
		if !available {
			continue
		}
		jobID := stringValue(scoreDoc["job_id"])
		if jobID == "" {
			continue
		}
		eligible = append(eligible, scoreDoc)
		if !seenJobIDs[jobID] {
			seenJobIDs[jobID] = true
			jobIDs = append(jobIDs, jobID)
		}
	}

	// Load referenced jobs to check open state and updated_at.
	jobsByID := map[string]bson.M{}
	if len(jobIDs) > 0 {
		objIDs := []primitive.ObjectID{}
		for _, jobID := range jobIDs {
			objID, parseErr := primitive.ObjectIDFromHex(jobID)
			if parseErr == nil {
				objIDs = append(objIDs, objID)
			}
		}
		if len(objIDs) > 0 {
			jobCursor, jobErr := jobCollection.Aggregate(context.Background(), bson.A{
				bson.M{"$match": bson.M{"_id": bson.M{"$in": objIDs}}},
				bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
				bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
			})
			if jobErr != nil {
				return jobErr
			}
			defer jobCursor.Close(context.Background())
			for jobCursor.Next(context.Background()) {
				var jobDoc bson.M
				if decodeErr := jobCursor.Decode(&jobDoc); decodeErr != nil {
					return decodeErr
				}
				if id, ok := jobDoc["_id"].(primitive.ObjectID); ok {
					jobsByID[id.Hex()] = jobDoc
				} else if id, ok := jobDoc["_id"].(string); ok {
					jobsByID[id] = jobDoc
				}
			}
		}
	}

	type rankedEntry struct {
		jobID         string
		weightedScore float64
		prefsMet      int
		updatedAt     int64
		scoreDoc      bson.M
		jobDoc        bson.M
	}
	entries := []rankedEntry{}
	for _, scoreDoc := range eligible {
		jobID := stringValue(scoreDoc["job_id"])
		jobDoc, ok := jobsByID[jobID]
		if !ok {
			continue
		}
		if open, ok := jobDoc["is_open"].(bool); ok && !open {
			continue
		}
		entries = append(entries, rankedEntry{
			jobID:         jobID,
			weightedScore: topListNumeric(scoreDoc["weighted_score"]),
			prefsMet:      topListPreferencesMetCount(scoreDoc),
			updatedAt:     topListTimestampSeconds(jobDoc["updated_at"]),
			scoreDoc:      scoreDoc,
			jobDoc:        jobDoc,
		})
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].weightedScore != entries[j].weightedScore {
			return entries[i].weightedScore > entries[j].weightedScore
		}
		if entries[i].prefsMet != entries[j].prefsMet {
			return entries[i].prefsMet > entries[j].prefsMet
		}
		if entries[i].updatedAt != entries[j].updatedAt {
			return entries[i].updatedAt > entries[j].updatedAt
		}
		return strings.ToLower(entries[i].jobID) > strings.ToLower(entries[j].jobID)
	})
	limit := resolveTopJobsLimit()
	if len(entries) > limit {
		entries = entries[:limit]
	}
	topEntries := make([]bson.M, 0, len(entries))
	for _, entry := range entries {
		topEntries = append(topEntries, bson.M{
			"job_id": entry.jobID,
			"score":  topListNormalizeScoreSnapshot(entry.scoreDoc),
			"job":    topListNormalizeJobSnapshot(entry.jobDoc),
		})
	}

	for attempt := 0; attempt < 5; attempt++ {
		version := int64(0)
		if existingFound {
			version = int64(topListNumeric(existingTopList["version"]))
		}
		now := time.Now().UTC()
		updateDoc := bson.M{
			"$set": bson.M{
				"identity_id":    identityID,
				"entries":        topEntries,
				"schema_version": 2,
				"version":        version + 1,
				"updated_at":     bson.M{"seconds": now.Unix(), "nanos": 0},
			},
			"$unset": bson.M{"job_ids": ""},
		}
		if existingFound {
			versionFilter := bson.M{"identity_id": identityID, "version": version}
			if version == 0 {
				versionFilter = bson.M{
					"identity_id": identityID,
					"$or": bson.A{
						bson.M{"version": 0},
						bson.M{"version": bson.M{"$exists": false}},
					},
				}
			}
			updateResult, updateErr := topListsCollection.UpdateOne(context.Background(), versionFilter, updateDoc)
			if updateErr != nil {
				return updateErr
			}
			if updateResult == nil || updateResult.MatchedCount > 0 {
				return nil
			}
			// Version conflict: reload and retry.
			var refreshed bson.M
			if findErr := topListsCollection.FindOne(context.Background(), bson.M{"identity_id": identityID}).Decode(&refreshed); findErr == nil {
				existingTopList = refreshed
			}
			continue
		}
		insertDoc := bson.M{
			"identity_id":    identityID,
			"entries":        topEntries,
			"schema_version": 2,
			"version":        int64(1),
			"updated_at":     bson.M{"seconds": now.Unix(), "nanos": 0},
		}
		if _, insertErr := topListsCollection.InsertOne(context.Background(), insertDoc); insertErr != nil {
			if mongo.IsDuplicateKeyError(insertErr) {
				var refreshed bson.M
				if findErr := topListsCollection.FindOne(context.Background(), bson.M{"identity_id": identityID}).Decode(&refreshed); findErr == nil {
					existingTopList = refreshed
					existingFound = true
				}
				continue
			}
			return insertErr
		}
		return nil
	}
	return errors.New("top job list refresh exceeded retry limit")
}

func stringValue(value interface{}) string {
	if str, ok := value.(string); ok {
		return str
	}
	return ""
}
