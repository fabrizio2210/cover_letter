package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	apptest "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type aggregateResult struct {
	cursor MongoCursorIface
	err    error
}

type mockMongoClient struct {
	collections map[string]*mockMongoCollection
}

func (m *mockMongoClient) Database(name string) MongoDatabaseIface {
	return &mockMongoDatabase{collections: m.collections}
}

type mockMongoDatabase struct {
	collections map[string]*mockMongoCollection
}

func (m *mockMongoDatabase) Collection(name string) MongoCollectionIface {
	if col, ok := m.collections[name]; ok {
		return col
	}
	col := &mockMongoCollection{}
	m.collections[name] = col
	return col
}

type mockMongoCollection struct {
	aggregateResults []aggregateResult
	aggregateCursor  MongoCursorIface
	aggregateErr     error
	insertResult     *mongo.InsertOneResult
	insertErr        error
	findOneResult    MongoSingleResultIface
	updateResult     *mongo.UpdateResult
	updateErr        error
	deleteResult     *mongo.DeleteResult
	deleteErr        error

	aggregateCalls int

	lastAggregatePipeline interface{}
	lastInsertDoc         interface{}
	lastFindOneFilter     interface{}
	lastUpdateFilter      interface{}
	lastUpdateDoc         interface{}
	lastDeleteFilter      interface{}
}

func (m *mockMongoCollection) Aggregate(_ context.Context, pipeline interface{}) (MongoCursorIface, error) {
	m.aggregateCalls++
	m.lastAggregatePipeline = pipeline
	if len(m.aggregateResults) > 0 {
		res := m.aggregateResults[0]
		m.aggregateResults = m.aggregateResults[1:]
		return res.cursor, res.err
	}
	return m.aggregateCursor, m.aggregateErr
}

func (m *mockMongoCollection) InsertOne(_ context.Context, doc interface{}) (*mongo.InsertOneResult, error) {
	m.lastInsertDoc = doc
	return m.insertResult, m.insertErr
}

func (m *mockMongoCollection) FindOne(_ context.Context, filter interface{}) MongoSingleResultIface {
	m.lastFindOneFilter = filter
	return m.findOneResult
}

func (m *mockMongoCollection) UpdateOne(_ context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error) {
	m.lastUpdateFilter = filter
	m.lastUpdateDoc = update
	return m.updateResult, m.updateErr
}

func (m *mockMongoCollection) UpdateMany(_ context.Context, filter interface{}, update interface{}) (*mongo.UpdateResult, error) {
	m.lastUpdateFilter = filter
	m.lastUpdateDoc = update
	return m.updateResult, m.updateErr
}

func (m *mockMongoCollection) DeleteOne(_ context.Context, filter interface{}) (*mongo.DeleteResult, error) {
	m.lastDeleteFilter = filter
	return m.deleteResult, m.deleteErr
}

type mockMongoCursor struct {
	docs      []bson.M
	index     int
	decodeErr error
	allErr    error
}

func (m *mockMongoCursor) All(_ context.Context, result interface{}) error {
	if m.allErr != nil {
		return m.allErr
	}
	target, ok := result.(*[]bson.M)
	if ok {
		*target = append((*target)[:0], m.docs...)
	}
	return nil
}

func (m *mockMongoCursor) Next(_ context.Context) bool {
	return m.index < len(m.docs)
}

func (m *mockMongoCursor) Decode(v interface{}) error {
	if m.decodeErr != nil {
		return m.decodeErr
	}
	if m.index >= len(m.docs) {
		return errors.New("no more items")
	}
	target, ok := v.(*bson.M)
	if !ok {
		return errors.New("unsupported decode target type")
	}
	*target = m.docs[m.index]
	m.index++
	return nil
}

func (m *mockMongoCursor) Close(_ context.Context) error { return nil }

type mockMongoSingleResult struct {
	doc bson.M
	err error
}

func (m *mockMongoSingleResult) Decode(v interface{}) error {
	if m.err != nil {
		return m.err
	}
	target, ok := v.(*bson.M)
	if !ok {
		return errors.New("unsupported decode target type")
	}
	*target = m.doc
	return nil
}

func setMockClient(col map[string]*mockMongoCollection) func() {
	orig := getMongoClient
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{collections: col}
	})
	return func() { getMongoClient = orig }
}

func identityOwnershipCollection() *mockMongoCollection {
	return &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
}

func setQueuePushProviderForTest(provider func(ctx context.Context, queueName string, payload []byte) error) func() {
	origQueue := queuePush
	origRetirement := retirementCheckEnqueue
	SetQueuePushProvider(provider)
	return func() {
		queuePush = origQueue
		retirementCheckEnqueue = origRetirement
	}
}

func setScoringQueuePushProviderForTest(provider func(ctx context.Context, queueName string, payload []byte) error) func() {
	orig := scoringQueuePush
	SetScoringQueuePushProvider(provider)
	return func() { scoringQueuePush = orig }
}

func setSubscribeChannelProviderForTest(provider func(ctx context.Context, channelName string) (<-chan *redis.Message, func() error)) func() {
	orig := subscribeChannel
	SetSubscribeChannelProvider(provider)
	return func() { subscribeChannel = orig }
}

func newJSONRequest(t *testing.T, method, path string, body interface{}) *http.Request {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequest(method, path, bytes.NewBuffer(b))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func decodeBodyMap(t *testing.T, payload []byte) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode body map: %v", err)
	}
	return out
}

func decodeBodySliceMap(t *testing.T, payload []byte) []map[string]interface{} {
	t.Helper()
	var out []map[string]interface{}
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode body slice: %v", err)
	}
	return out
}

func decodeBodyPaginatedMap(t *testing.T, payload []byte) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("decode paginated body: %v", err)
	}
	return out
}

func waitUntil(timeout time.Duration, fn func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fn()
}

func TestNormalizeObjectIDValue(t *testing.T) {
	oid := primitive.NewObjectID()
	if got, ok := normalizeObjectIDValue(oid); !ok || got != oid.Hex() {
		t.Fatalf("expected object id hex, got ok=%v value=%q", ok, got)
	}
	if got, ok := normalizeObjectIDValue("abc"); !ok || got != "abc" {
		t.Fatalf("expected string passthrough, got ok=%v value=%q", ok, got)
	}
	if got, ok := normalizeObjectIDValue(10); ok || got != "" {
		t.Fatalf("expected unsupported type to fail, got ok=%v value=%q", ok, got)
	}
}

func TestNormalizeCompanyInfoMapStripLegacyFieldMetadata(t *testing.T) {
	companyID := primitive.NewObjectID()
	fieldID := primitive.NewObjectID()
	raw := bson.M{
		"_id":        companyID,
		"name":       "Acme",
		"field_id":   fieldID,
		"field":      fieldID,
		"fieldInfo":  bson.M{"_id": fieldID},
		"field_info": bson.M{"id": fieldID.Hex()},
	}
	got, ok := normalizeCompanyInfoMap(raw)
	if !ok {
		t.Fatal("expected normalizeCompanyInfoMap to succeed")
	}
	if got["id"] != companyID.Hex() {
		t.Fatalf("expected company id normalization, got %v", got["id"])
	}
	if got["name"] != "Acme" {
		t.Fatalf("expected name to be preserved, got %v", got["name"])
	}
	for _, key := range []string{"field_id", "field", "fieldInfo", "field_info"} {
		if _, ok := got[key]; ok {
			t.Fatalf("expected legacy %s to be removed, got %v", key, got[key])
		}
	}
}

func TestJobMatchesIdentityKeepsUnscoredJobsVisible(t *testing.T) {
	job := bson.M{"id": "job-1", "company_info": bson.M{"field_id": "field-1"}}
	if !jobMatchesIdentity(job, "identity-1") {
		t.Fatal("expected unscored job to remain visible for selected identity")
	}
	if !jobMatchesIdentity(job, "") {
		t.Fatal("expected empty identity to match")
	}
}

func TestNormalizeJobDocStripsLegacyFieldMetadataFromSnapshot(t *testing.T) {
	doc := bson.M{
		"id": "job-1",
		"company_info": bson.M{
			"id":         "company-1",
			"name":       "Acme",
			"field_id":   "field-1",
			"field":      "field-1",
			"field_info": bson.M{"id": "field-1"},
		},
	}
	normalized := normalizeJobDoc(doc)
	companyInfo, ok := normalized["company_info"].(bson.M)
	if !ok {
		t.Fatalf("expected company_info bson.M, got %T", normalized["company_info"])
	}
	if companyInfo["name"] != "Acme" {
		t.Fatalf("expected company name to be preserved, got %v", companyInfo["name"])
	}
	for _, key := range []string{"field_id", "field", "fieldInfo", "field_info"} {
		if _, exists := companyInfo[key]; exists {
			t.Fatalf("expected legacy %s to be removed", key)
		}
	}
}

func TestNormalizeScoreDoc(t *testing.T) {
	scoreID := primitive.NewObjectID()
	jobID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	doc := bson.M{
		"_id":         scoreID,
		"job_id":      jobID,
		"identity_id": identityID,
		"preference_scores": bson.A{
			bson.M{"preference_key": "remote"},
		},
	}

	normalizeScoreDoc(doc)

	if doc["id"] != scoreID.Hex() {
		t.Fatalf("expected score id hex, got %v", doc["id"])
	}
	if doc["job_id"] != jobID.Hex() {
		t.Fatalf("expected job id hex, got %v", doc["job_id"])
	}
	if doc["identity_id"] != identityID.Hex() {
		t.Fatalf("expected identity id hex, got %v", doc["identity_id"])
	}
	list, ok := doc["preference_scores"].([]bson.M)
	if !ok || len(list) != 1 {
		t.Fatalf("expected normalized preference_scores list, got %#v", doc["preference_scores"])
	}
}

func TestNormalizeJobDoc(t *testing.T) {
	jobID := primitive.NewObjectID()
	companyID := primitive.NewObjectID()
	doc := bson.M{
		"_id":     jobID,
		"company": companyID,
		"companyInfo": bson.M{
			"_id": primitive.NewObjectID(),
		},
	}

	normalizeJobDoc(doc)

	if doc["id"] != jobID.Hex() {
		t.Fatalf("expected job id to be normalized, got %v", doc["id"])
	}
	if doc["company_id"] != companyID.Hex() {
		t.Fatalf("expected company_id to be normalized, got %v", doc["company_id"])
	}
	if _, ok := doc["company_info"]; !ok {
		t.Fatalf("expected company_info to be present: %#v", doc)
	}
}

func TestCollectionHasDocuments(t *testing.T) {
	col := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}},
	}
	if !collectionHasDocuments(col) {
		t.Fatal("expected collection to have documents")
	}

	colEmpty := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{}},
	}
	if collectionHasDocuments(colEmpty) {
		t.Fatal("expected collection to be empty")
	}

	colErr := &mockMongoCollection{aggregateErr: errors.New("boom")}
	if collectionHasDocuments(colErr) {
		t.Fatal("expected aggregate error to return false")
	}
}

func TestJobDescriptionsCollection_ReturnsPrimary(t *testing.T) {
	jobDescriptions := &mockMongoCollection{aggregateCursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	col, _, _ := jobDescriptionsCollection()
	if col != jobDescriptions {
		t.Fatal("expected job-descriptions collection to be returned")
	}
}

func TestLoadNormalizedScoreDocs(t *testing.T) {
	jobID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	col := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{{
			"_id":               primitive.NewObjectID(),
			"job_id":            jobID,
			"identity_id":       identityID,
			"preference_scores": bson.A{bson.M{"preference_key": "remote"}},
		}}},
	}

	out, err := loadNormalizedScoreDocs(col, bson.M{"job_id": jobID.Hex()})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("expected one score doc, got %d", len(out))
	}
	if out[0]["job_id"] != jobID.Hex() {
		t.Fatalf("expected normalized job_id, got %v", out[0]["job_id"])
	}

	pipeline, ok := col.lastAggregatePipeline.(bson.A)
	if !ok || len(pipeline) != 1 {
		t.Fatalf("expected one-stage pipeline with match, got %#v", col.lastAggregatePipeline)
	}
}

func TestGetJobPreferenceScores_InvalidIDs(t *testing.T) {
	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-preference-scores?job_id=bad", nil)
	GetJobPreferenceScores(c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid job_id, got %d", w.Code)
	}

	c2, w2 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-preference-scores?identity_id=bad", nil)
	GetJobPreferenceScores(c2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid identity_id, got %d", w2.Code)
	}
}

func TestGetJobPreferenceScores_SuccessAndMatchPipeline(t *testing.T) {
	jobID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	scoreCol := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{{
			"_id":               primitive.NewObjectID(),
			"job_id":            jobID,
			"identity_id":       identityID,
			"preference_scores": bson.A{bson.M{"preference_key": "impact"}},
		}}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{"job-preference-scores": scoreCol})
	defer cleanup()

	url := "/api/job-preference-scores?job_id=" + jobID.Hex() + "&identity_id=" + identityID.Hex()
	c, w := apptest.CreateGinTestContext(http.MethodGet, url, nil)
	GetJobPreferenceScores(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	out := decodeBodySliceMap(t, w.Body.Bytes())
	if len(out) != 1 {
		t.Fatalf("expected one item, got %d", len(out))
	}
	if out[0]["job_id"] != jobID.Hex() {
		t.Fatalf("expected response to include normalized job_id, got %v", out[0]["job_id"])
	}

	pipeline, ok := scoreCol.lastAggregatePipeline.(bson.A)
	if !ok || len(pipeline) != 1 {
		t.Fatalf("expected aggregate match pipeline, got %#v", scoreCol.lastAggregatePipeline)
	}
	matchStage, ok := pipeline[0].(bson.M)
	if !ok {
		t.Fatalf("expected bson.M match stage, got %T", pipeline[0])
	}
	match, ok := matchStage["$match"].(bson.M)
	if !ok {
		t.Fatalf("expected $match bson.M, got %#v", matchStage)
	}
	if match["job_id"] != jobID.Hex() || match["identity_id"] != identityID.Hex() {
		t.Fatalf("unexpected match stage: %#v", match)
	}
}

func TestGetJobPreferenceScores_AggregateError(t *testing.T) {
	scoreCol := &mockMongoCollection{aggregateErr: errors.New("aggregate failed")}
	cleanup := setMockClient(map[string]*mockMongoCollection{"job-preference-scores": scoreCol})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-preference-scores", nil)
	GetJobPreferenceScores(c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}
}

func TestGetJobDescriptions_Success(t *testing.T) {
	jobID := primitive.NewObjectID()
	companyID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	userID := "user-42"
	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{
				"_id":      jobID,
				"company":  companyID,
				"title":    "Backend Engineer",
				"location": "Remote",
			}}}},
		},
	}
	jobScores := &mockMongoCollection{aggregateCursor: &mockMongoCursor{docs: []bson.M{}}}
	identities := &mockMongoCollection{findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": identityID}}}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions":      jobDescriptions,
		"job-preference-scores": jobScores,
		"identities":            identities,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?identity_id="+identityID.Hex(), nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	itemsRaw, ok := body["items"].([]interface{})
	if !ok {
		t.Fatalf("expected items array, got %#v", body["items"])
	}
	if len(itemsRaw) != 1 {
		t.Fatalf("expected one job, got %d", len(itemsRaw))
	}
	item, ok := itemsRaw[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected first item object, got %T", itemsRaw[0])
	}
	if item["id"] != jobID.Hex() {
		t.Fatalf("expected normalized id, got %v", item["id"])
	}
	if item["company_id"] != companyID.Hex() {
		t.Fatalf("expected normalized company_id, got %v", item["company_id"])
	}
	if body["page"] != float64(1) || body["page_size"] != float64(25) {
		t.Fatalf("expected default pagination metadata, got %#v", body)
	}

	pipeline, ok := jobDescriptions.lastAggregatePipeline.(bson.A)
	if !ok || len(pipeline) != 2 {
		t.Fatalf("expected lookup+unwind pipeline, got %#v", jobDescriptions.lastAggregatePipeline)
	}
	lookupStage, ok := pipeline[0].(bson.M)
	if !ok {
		t.Fatalf("expected bson.M lookup stage, got %T", pipeline[0])
	}
	lookupDoc, ok := lookupStage["$lookup"].(bson.M)
	if !ok {
		t.Fatalf("expected $lookup document, got %#v", lookupStage)
	}
	if lookupDoc["localField"] != "company" {
		t.Fatalf("expected lookup localField=company, got %#v", lookupDoc["localField"])
	}
}

func TestIsDefaultTopJobsQueryPredicate(t *testing.T) {
	base := jobDescriptionsQueryParams{
		Page:       1,
		PageSize:   25,
		IdentityID: primitive.NewObjectID().Hex(),
		SortBy:     defaultJobsSortBy,
		SortDir:    defaultJobsSortDir,
	}
	if !isDefaultTopJobsQuery(base) {
		t.Fatal("expected default identity query to use top-job fast path")
	}
	cases := []func(q *jobDescriptionsQueryParams){
		func(q *jobDescriptionsQueryParams) { q.IdentityID = "" },
		func(q *jobDescriptionsQueryParams) { q.CompanyID = primitive.NewObjectID().Hex() },
		func(q *jobDescriptionsQueryParams) { q.Search = "engineer" },
		func(q *jobDescriptionsQueryParams) { q.ScoreThreshold = 1.5 },
		func(q *jobDescriptionsQueryParams) { q.MinPreferencesMet = 1 },
		func(q *jobDescriptionsQueryParams) { q.RemoteOnly = true },
		func(q *jobDescriptionsQueryParams) { q.HideClosed = true },
		func(q *jobDescriptionsQueryParams) { q.SortBy = "created_at" },
		func(q *jobDescriptionsQueryParams) { q.SortDir = "asc" },
	}
	for index, mutate := range cases {
		query := base
		mutate(&query)
		if isDefaultTopJobsQuery(query) {
			t.Fatalf("case %d: expected non-default query to bypass top-job fast path", index)
		}
	}
}

func TestGetJobDescriptions_DefaultQueryServesTopJobListFastPath(t *testing.T) {
	jobA := primitive.NewObjectID()
	jobB := primitive.NewObjectID()
	jobClosed := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	userID := "user-42"

	jobDescriptions := &mockMongoCollection{}
	topLists := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{
			"identity_id":    identityID.Hex(),
			"schema_version": 2,
			"version":        2,
			"entries": bson.A{
				bson.M{
					"job_id": jobB.Hex(),
					"score": bson.M{
						"id":                       "score-b",
						"job_id":                   jobB.Hex(),
						"identity_id":              identityID.Hex(),
						"scoring_status":           "scored",
						"weighted_score":           5.0,
						"weighted_score_available": true,
						"preference_scores": bson.A{
							bson.M{"preference_key": "remote", "score": int32(5), "score_available": true},
						},
					},
					"job": bson.M{
						"id":           jobB.Hex(),
						"title":        "Top",
						"description":  "Top description",
						"company_info": bson.M{"id": "company-1", "name": "Acme"},
						"company_id":   "company-1",
						"updated_at":   bson.M{"seconds": int64(200), "nanos": int32(0)},
					},
				},
				bson.M{
					"job_id": jobClosed.Hex(),
					"score":  bson.M{"job_id": jobClosed.Hex(), "identity_id": identityID.Hex(), "weighted_score": 5.0},
					"job": bson.M{
						"id":      jobClosed.Hex(),
						"title":   "Closed",
						"is_open": false,
					},
				},
				bson.M{
					"job_id": jobA.Hex(),
					"score": bson.M{
						"id":                       "score-a",
						"job_id":                   jobA.Hex(),
						"identity_id":              identityID.Hex(),
						"scoring_status":           "scored",
						"weighted_score":           4.0,
						"weighted_score_available": true,
						"preference_scores":        bson.A{},
					},
					"job": bson.M{
						"id":          jobA.Hex(),
						"title":       "Lower",
						"description": "Lower description",
					},
				},
			},
		}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"top-job-lists":    topLists,
	})
	defer cleanup()

	url := "/api/job-descriptions?page=1&page_size=25&identity_id=" + identityID.Hex() +
		"&score_threshold=0&remote_only=false&hide_closed=false&sort_by=score&sort_dir=desc"
	c, w := apptest.CreateGinTestContext(http.MethodGet, url, nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	items, _ := body["items"].([]interface{})
	if len(items) != 2 {
		t.Fatalf("expected 2 open jobs from top list, got %d: %#v", len(items), items)
	}
	first, _ := items[0].(map[string]interface{})
	second, _ := items[1].(map[string]interface{})
	if first["id"] != jobB.Hex() || second["id"] != jobA.Hex() {
		t.Fatalf("expected top-list order [B, A], got [%v, %v]", first["id"], second["id"])
	}
	firstScore, ok := first["score"].(map[string]interface{})
	if !ok || firstScore["weighted_score"] != float64(5) {
		t.Fatalf("expected embedded score for top job, got %#v", first["score"])
	}
	firstCompany, ok := first["company_info"].(map[string]interface{})
	if !ok || firstCompany["name"] != "Acme" {
		t.Fatalf("expected embedded company snapshot, got %#v", first["company_info"])
	}
	if body["total_count"] != float64(2) {
		t.Fatalf("expected total_count=2, got %v", body["total_count"])
	}
	if jobDescriptions.aggregateCalls != 0 {
		t.Fatalf("expected fast path not to query job-descriptions, got %d aggregate calls", jobDescriptions.aggregateCalls)
	}
	if topLists.aggregateCalls != 0 {
		t.Fatalf("expected fast path not to query top-job-lists aggregate, got %d", topLists.aggregateCalls)
	}
}

func TestGetJobDescriptions_TopJobListLegacyDocFallsBackToFullQuery(t *testing.T) {
	jobID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	userID := "user-42"
	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": jobID, "title": "Legacy"}}}},
		},
	}
	jobScores := &mockMongoCollection{aggregateCursor: &mockMongoCursor{docs: []bson.M{}}}
	identities := &mockMongoCollection{findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": identityID}}}
	topLists := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{
			"identity_id": identityID.Hex(),
			"job_ids":     bson.A{jobID.Hex()},
			"version":     1,
		}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions":      jobDescriptions,
		"job-preference-scores": jobScores,
		"identities":            identities,
		"top-job-lists":         topLists,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?identity_id="+identityID.Hex(), nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	items, _ := body["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected fallback to return one job, got %d", len(items))
	}
	if jobDescriptions.aggregateCalls == 0 {
		t.Fatal("expected legacy top-list document to trigger full query fallback")
	}
}

func TestGetJobDescriptions_TopJobListPaginationAndEmpty(t *testing.T) {
	jobA := primitive.NewObjectID()
	jobB := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	userID := "user-42"

	newCollections := func(entries bson.A) (map[string]*mockMongoCollection, *mockMongoCollection) {
		jobDescriptions := &mockMongoCollection{}
		topLists := &mockMongoCollection{
			findOneResult: &mockMongoSingleResult{doc: bson.M{
				"identity_id": identityID.Hex(),
				"entries":     entries,
			}},
		}
		return map[string]*mockMongoCollection{
			"job-descriptions": jobDescriptions,
			"top-job-lists":    topLists,
		}, jobDescriptions
	}

	cols, _ := newCollections(bson.A{
		bson.M{"job_id": jobB.Hex(), "score": bson.M{"weighted_score": 5.0}, "job": bson.M{"id": jobB.Hex(), "title": "B"}},
		bson.M{"job_id": jobA.Hex(), "score": bson.M{"weighted_score": 4.0}, "job": bson.M{"id": jobA.Hex(), "title": "A"}},
	})
	cleanup := setMockClient(cols)
	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?identity_id="+identityID.Hex()+"&page=2&page_size=1", nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)
	cleanup()
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	items, _ := body["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected 1 item on page 2, got %d", len(items))
	}
	item, _ := items[0].(map[string]interface{})
	if item["id"] != jobA.Hex() {
		t.Fatalf("expected second-ranked job A, got %v", item["id"])
	}
	if body["total_count"] != float64(2) || body["total_pages"] != float64(2) || body["has_prev_page"] != true {
		t.Fatalf("unexpected pagination metadata: %#v", body)
	}

	cols, jobDescriptions := newCollections(bson.A{})
	cleanup = setMockClient(cols)
	c2, w2 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?identity_id="+identityID.Hex(), nil)
	c2.Set("userId", userID)
	GetJobDescriptions(c2)
	cleanup()
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty top list, got %d: %s", w2.Code, w2.Body.String())
	}
	body2 := decodeBodyPaginatedMap(t, w2.Body.Bytes())
	items2, _ := body2["items"].([]interface{})
	if len(items2) != 0 || body2["total_count"] != float64(0) {
		t.Fatalf("expected empty list response, got %#v", body2)
	}
	if jobDescriptions.aggregateCalls != 0 {
		t.Fatalf("expected empty top list not to query job-descriptions, got %d aggregate calls", jobDescriptions.aggregateCalls)
	}
}

func TestGetJobDescriptions_SlowPathEmbedsScoreInItems(t *testing.T) {
	jobID := primitive.NewObjectID()
	identityID := primitive.NewObjectID()
	userID := "user-42"
	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": jobID, "title": "Filtered Job"}}}},
		},
	}
	jobScores := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{{
			"_id":                      primitive.NewObjectID(),
			"job_id":                   jobID.Hex(),
			"identity_id":              identityID.Hex(),
			"scoring_status":           "scored",
			"weighted_score":           4.25,
			"weighted_score_available": true,
			"preference_scores": bson.A{
				bson.M{"preference_key": "remote", "score": int32(4), "score_available": true},
			},
		}}},
	}
	identities := &mockMongoCollection{findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": identityID}}}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions":      jobDescriptions,
		"job-preference-scores": jobScores,
		"identities":            identities,
	})
	defer cleanup()

	url := "/api/job-descriptions?identity_id=" + identityID.Hex() + "&search=Filtered"
	c, w := apptest.CreateGinTestContext(http.MethodGet, url, nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	items, _ := body["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected one item, got %d", len(items))
	}
	item, _ := items[0].(map[string]interface{})
	score, ok := item["score"].(map[string]interface{})
	if !ok || score["weighted_score"] != float64(4.25) {
		t.Fatalf("expected embedded score on slow-path item, got %#v", item["score"])
	}
}

func TestGetJobDescriptions_ScoreThresholdFilter(t *testing.T) {
	jobHigh := primitive.NewObjectID()
	jobAtThreshold := primitive.NewObjectID()
	jobLow := primitive.NewObjectID()
	jobUnscored := primitive.NewObjectID()
	userID := "user-42"

	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{
				{"_id": jobHigh, "title": "High"},
				{"_id": jobAtThreshold, "title": "At threshold"},
				{"_id": jobLow, "title": "Low"},
				{"_id": jobUnscored, "title": "Unscored"},
			}}},
		},
	}
	jobScores := &mockMongoCollection{
		aggregateCursor: &mockMongoCursor{docs: []bson.M{
			{"_id": primitive.NewObjectID(), "job_id": jobHigh.Hex(), "weighted_score": 4.0},
			{"_id": primitive.NewObjectID(), "job_id": jobAtThreshold.Hex(), "weighted_score": 2.5},
			{"_id": primitive.NewObjectID(), "job_id": jobLow.Hex(), "weighted_score": 1.0},
		}},
	}
	identities := &mockMongoCollection{findOneResult: &mockMongoSingleResult{doc: bson.M{}}}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions":      jobDescriptions,
		"job-preference-scores": jobScores,
		"identities":            identities,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?score_threshold=2.5", nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	itemsRaw, ok := body["items"].([]interface{})
	if !ok {
		t.Fatalf("expected items array, got %#v", body["items"])
	}
	if len(itemsRaw) != 2 {
		t.Fatalf("expected two jobs with score >= 2.5, got %d", len(itemsRaw))
	}
	ids := map[string]bool{}
	for _, raw := range itemsRaw {
		item, _ := raw.(map[string]interface{})
		ids[item["id"].(string)] = true
	}
	if !ids[jobHigh.Hex()] || !ids[jobAtThreshold.Hex()] {
		t.Fatalf("expected jobs at or above threshold, got %v", ids)
	}
	if body["total_count"] != float64(2) {
		t.Fatalf("expected total_count=2, got %v", body["total_count"])
	}
}

func TestGetJobDescriptions_InvalidQueryParams(t *testing.T) {
	cases := []string{
		"/api/job-descriptions?page=0",
		"/api/job-descriptions?page_size=0",
		"/api/job-descriptions?page_size=101",
		"/api/job-descriptions?identity_id=bad",
		"/api/job-descriptions?company_id=bad",
		"/api/job-descriptions?score_threshold=not-a-number",
		"/api/job-descriptions?min_preferences_met=-1",
		"/api/job-descriptions?min_preferences_met=abc",
		"/api/job-descriptions?remote_only=not-a-bool",
		"/api/job-descriptions?hide_closed=not-a-bool",
		"/api/job-descriptions?sort_by=bad",
		"/api/job-descriptions?sort_dir=bad",
	}

	for _, url := range cases {
		c, w := apptest.CreateGinTestContext(http.MethodGet, url, nil)
		GetJobDescriptions(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", url, w.Code)
		}
	}
}

func TestGetJobDescriptions_HideClosedFilter(t *testing.T) {
	openJobID := primitive.NewObjectID()
	closedJobID := primitive.NewObjectID()
	userID := "user-42"

	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{
				{"_id": openJobID, "title": "Open Role"},
				{"_id": closedJobID, "title": "Closed Role", "is_open": false},
			}}},
		},
	}
	jobScores := &mockMongoCollection{aggregateCursor: &mockMongoCursor{docs: []bson.M{}}}
	identities := &mockMongoCollection{findOneResult: &mockMongoSingleResult{doc: bson.M{}}}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions":      jobDescriptions,
		"job-preference-scores": jobScores,
		"identities":            identities,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?hide_closed=true", nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	itemsRaw, ok := body["items"].([]interface{})
	if !ok {
		t.Fatalf("expected items array, got %#v", body["items"])
	}
	if len(itemsRaw) != 1 {
		t.Fatalf("expected only the open job, got %d items", len(itemsRaw))
	}
	item, ok := itemsRaw[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected first item object, got %T", itemsRaw[0])
	}
	if item["id"] != openJobID.Hex() {
		t.Fatalf("expected open job id, got %v", item["id"])
	}
}

func TestGetJobDescriptions_MinPreferencesMetFilter(t *testing.T) {
	jobA := primitive.NewObjectID()
	jobB := primitive.NewObjectID()
	jobC := primitive.NewObjectID()
	jobD := primitive.NewObjectID()
	userID := "user-42"

	newClient := func() map[string]*mockMongoCollection {
		return map[string]*mockMongoCollection{
			"job-descriptions": &mockMongoCollection{
				aggregateResults: []aggregateResult{
					{cursor: &mockMongoCursor{docs: []bson.M{
						{"_id": jobA, "title": "Two met"},
						{"_id": jobB, "title": "One met"},
						{"_id": jobC, "title": "Unscored"},
						{"_id": jobD, "title": "All N/A"},
					}}},
				},
			},
			"job-preference-scores": &mockMongoCollection{
				aggregateCursor: &mockMongoCursor{docs: []bson.M{
					{
						"_id":            primitive.NewObjectID(),
						"job_id":         jobA.Hex(),
						"identity_id":    primitive.NewObjectID().Hex(),
						"weighted_score": 5.0,
						"preference_scores": bson.A{
							bson.M{"preference_key": "a", "score": 5, "score_available": true},
							bson.M{"preference_key": "b", "score": 5, "score_available": true},
							bson.M{"preference_key": "c", "score": 0, "score_available": false},
						},
					},
					{
						"_id":            primitive.NewObjectID(),
						"job_id":         jobB.Hex(),
						"identity_id":    primitive.NewObjectID().Hex(),
						"weighted_score": 4.0,
						"preference_scores": bson.A{
							// Legacy entry without score_available defaults to available.
							bson.M{"preference_key": "a", "score": 4},
							bson.M{"preference_key": "b", "score": 0, "score_available": false},
						},
					},
					{
						"_id":            primitive.NewObjectID(),
						"job_id":         jobD.Hex(),
						"identity_id":    primitive.NewObjectID().Hex(),
						"weighted_score": 0.0,
						"preference_scores": bson.A{
							bson.M{"preference_key": "a", "score": 0, "score_available": false},
						},
					},
				}},
			},
		}
	}

	cleanup := setMockClient(newClient())
	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?min_preferences_met=2", nil)
	c.Set("userId", userID)
	GetJobDescriptions(c)
	cleanup()

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	body := decodeBodyPaginatedMap(t, w.Body.Bytes())
	itemsRaw, ok := body["items"].([]interface{})
	if !ok {
		t.Fatalf("expected items array, got %#v", body["items"])
	}
	if len(itemsRaw) != 1 {
		t.Fatalf("expected only the two-met job, got %d items", len(itemsRaw))
	}
	item, _ := itemsRaw[0].(map[string]interface{})
	if item["id"] != jobA.Hex() {
		t.Fatalf("expected jobA, got %v", item["id"])
	}
	if body["total_count"] != float64(1) {
		t.Fatalf("expected total_count=1, got %v", body["total_count"])
	}

	cleanup = setMockClient(newClient())
	c2, w2 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions?min_preferences_met=1", nil)
	c2.Set("userId", userID)
	GetJobDescriptions(c2)
	cleanup()

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	body2 := decodeBodyPaginatedMap(t, w2.Body.Bytes())
	items2, _ := body2["items"].([]interface{})
	if len(items2) != 2 {
		t.Fatalf("expected two jobs with at least one met preference, got %d", len(items2))
	}
	if body2["total_count"] != float64(2) {
		t.Fatalf("expected total_count=2, got %v", body2["total_count"])
	}

	cleanup = setMockClient(newClient())
	c3, w3 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions", nil)
	c3.Set("userId", userID)
	GetJobDescriptions(c3)
	cleanup()

	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w3.Code, w3.Body.String())
	}
	body3 := decodeBodyPaginatedMap(t, w3.Body.Bytes())
	items3, _ := body3["items"].([]interface{})
	if len(items3) != 4 {
		t.Fatalf("expected all 4 jobs by default, got %d", len(items3))
	}
}

func TestGetJobDescriptions_ScoreSortTieBreaksByPreferencesMet(t *testing.T) {
	jobOneMet := primitive.NewObjectID()
	jobTwoMet := primitive.NewObjectID()
	userID := "user-42"

	newClient := func() map[string]*mockMongoCollection {
		return map[string]*mockMongoCollection{
			"job-descriptions": &mockMongoCollection{
				aggregateResults: []aggregateResult{
					{cursor: &mockMongoCursor{docs: []bson.M{
						{"_id": jobOneMet, "title": "One met"},
						{"_id": jobTwoMet, "title": "Two met"},
					}}},
				},
			},
			"job-preference-scores": &mockMongoCollection{
				aggregateCursor: &mockMongoCursor{docs: []bson.M{
					{
						"_id":            primitive.NewObjectID(),
						"job_id":         jobOneMet.Hex(),
						"identity_id":    primitive.NewObjectID().Hex(),
						"weighted_score": 4.0,
						"preference_scores": bson.A{
							bson.M{"preference_key": "a", "score": 4, "score_available": true},
							bson.M{"preference_key": "b", "score": 0, "score_available": false},
						},
					},
					{
						"_id":            primitive.NewObjectID(),
						"job_id":         jobTwoMet.Hex(),
						"identity_id":    primitive.NewObjectID().Hex(),
						"weighted_score": 4.0,
						"preference_scores": bson.A{
							bson.M{"preference_key": "a", "score": 4, "score_available": true},
							bson.M{"preference_key": "b", "score": 4, "score_available": true},
						},
					},
				}},
			},
		}
	}

	assertOrder := func(url string, expectedFirst string) {
		t.Helper()
		cleanup := setMockClient(newClient())
		defer cleanup()
		c, w := apptest.CreateGinTestContext(http.MethodGet, url, nil)
		c.Set("userId", userID)
		GetJobDescriptions(c)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for %s, got %d: %s", url, w.Code, w.Body.String())
		}
		body := decodeBodyPaginatedMap(t, w.Body.Bytes())
		items, _ := body["items"].([]interface{})
		if len(items) != 2 {
			t.Fatalf("expected 2 jobs for %s, got %d", url, len(items))
		}
		first, _ := items[0].(map[string]interface{})
		if first["id"] != expectedFirst {
			t.Fatalf("expected first item %s for %s, got %v", expectedFirst, url, first["id"])
		}
	}

	assertOrder("/api/job-descriptions?sort_by=score&sort_dir=desc", jobTwoMet.Hex())
	assertOrder("/api/job-descriptions?sort_by=score&sort_dir=asc", jobOneMet.Hex())
}

func TestGetJobDescriptions_AggregateAndDecodeErrors(t *testing.T) {
	jobDescriptionsAggErr := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{err: errors.New("aggregate failed")},
		},
	}
	cleanupAgg := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptionsAggErr,
	})
	defer cleanupAgg()

	c1, w1 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions", nil)
	GetJobDescriptions(c1)
	if w1.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on aggregate error, got %d", w1.Code)
	}

	cleanupAgg()

	jobDescriptionsDecodeErr := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}, decodeErr: errors.New("decode failed")}},
		},
	}
	cleanupDecode := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptionsDecodeErr,
	})
	defer cleanupDecode()

	c2, w2 := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions", nil)
	GetJobDescriptions(c2)
	if w2.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on decode error, got %d", w2.Code)
	}
}

func TestGetJobDescription_NotFound(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions/id", nil)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	GetJobDescription(c)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestGetJobDescription_InvalidID(t *testing.T) {
	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions/bad", nil)
	c.Params = gin.Params{{Key: "id", Value: "bad-id"}}
	GetJobDescription(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestCreateJobDescription_SuccessWithExistingCompany(t *testing.T) {
	insertedID := primitive.NewObjectID()
	companyID := primitive.NewObjectID()
	jobDescriptions := &mockMongoCollection{
		insertResult: &mongo.InsertOneResult{InsertedID: insertedID},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{
				"_id":     insertedID,
				"company": companyID,
				"title":   "Platform Engineer",
			}}}},
		},
	}
	companies := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": companyID, "name": "Acme"}},
	}

	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"companies":        companies,
	})
	defer cleanup()

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions", map[string]interface{}{
		"title":        "Platform Engineer",
		"company_name": "Acme",
	})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", req)
	CreateJobDescription(c)

	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}
	out := decodeBodyMap(t, w.Body.Bytes())
	if out["id"] != insertedID.Hex() {
		t.Fatalf("expected normalized created id, got %v", out["id"])
	}

	insertDoc, ok := jobDescriptions.lastInsertDoc.(bson.M)
	if !ok {
		t.Fatalf("expected bson.M insert doc, got %T", jobDescriptions.lastInsertDoc)
	}
	if insertDoc["company"] != companyID {
		t.Fatalf("expected objectid company in insert doc, got %#v", insertDoc["company"])
	}
	if _, ok := insertDoc["created_at"].(timestampObject); !ok {
		t.Fatalf("expected created_at timestampObject, got %T", insertDoc["created_at"])
	}
}

func TestCreateJobDescription_ValidationAndErrors(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"companies":        &mockMongoCollection{},
	})
	defer cleanup()

	badReq, _ := http.NewRequest(http.MethodPost, "/api/job-descriptions", bytes.NewBufferString("bad json"))
	badReq.Header.Set("Content-Type", "application/json")
	c1, w1 := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", badReq)
	CreateJobDescription(c1)
	if w1.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid json, got %d", w1.Code)
	}

	reqNoTitle := newJSONRequest(t, http.MethodPost, "/api/job-descriptions", map[string]interface{}{"description": "x"})
	c2, w2 := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", reqNoTitle)
	CreateJobDescription(c2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing title, got %d", w2.Code)
	}

	reqBadURL := newJSONRequest(t, http.MethodPost, "/api/job-descriptions", map[string]interface{}{
		"title":      "Role",
		"source_url": "http://127.0.0.1/internal",
	})
	cBadURL, wBadURL := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", reqBadURL)
	CreateJobDescription(cBadURL)
	if wBadURL.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid source_url, got %d", wBadURL.Code)
	}

	reqBadCompany := newJSONRequest(t, http.MethodPost, "/api/job-descriptions", map[string]interface{}{
		"title":      "Role",
		"company_id": "bad-objectid",
	})
	c3, w3 := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", reqBadCompany)
	CreateJobDescription(c3)
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid company_id, got %d", w3.Code)
	}

	cleanup()

	jobDescriptionsInsertErr := &mockMongoCollection{
		insertErr: errors.New("insert failed"),
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanupInsertErr := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptionsInsertErr,
		"companies":        &mockMongoCollection{},
	})
	defer cleanupInsertErr()

	reqInsertErr := newJSONRequest(t, http.MethodPost, "/api/job-descriptions", map[string]interface{}{"title": "Role"})
	c4, w4 := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions", reqInsertErr)
	CreateJobDescription(c4)
	if w4.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for insert error, got %d", w4.Code)
	}
}

func TestUpdateJobDescription_Success(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		updateResult: &mongo.UpdateResult{MatchedCount: 1},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	companyID := primitive.NewObjectID()
	req := newJSONRequest(t, http.MethodPut, "/api/job-descriptions/id", map[string]interface{}{
		"company_id":      companyID.Hex(),
		"title":           "Senior Go Engineer",
		"description":     "desc",
		"location":        "Remote",
		"platform":        "greenhouse",
		"external_job_id": "123",
		"source_url":      "https://example.com",
	})
	c, w := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/id", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	UpdateJobDescription(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	updateDoc, ok := jobDescriptions.lastUpdateDoc.(bson.M)
	if !ok {
		t.Fatalf("expected update bson.M doc, got %T", jobDescriptions.lastUpdateDoc)
	}
	setDoc, ok := updateDoc["$set"].(bson.M)
	if !ok {
		t.Fatalf("expected $set doc, got %#v", updateDoc)
	}
	if setDoc["company"] != companyID {
		t.Fatalf("expected company objectid in update set, got %#v", setDoc["company"])
	}
	if _, ok := setDoc["updated_at"].(timestampObject); !ok {
		t.Fatalf("expected updated_at timestampObject, got %T", setDoc["updated_at"])
	}
}

func TestUpdateJobDescription_ValidationAndNotFound(t *testing.T) {
	cBadID, wBadID := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/bad", nil)
	cBadID.Params = gin.Params{{Key: "id", Value: "bad-id"}}
	UpdateJobDescription(cBadID)
	if wBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d", wBadID.Code)
	}

	jobDescriptions := &mockMongoCollection{
		updateResult:    &mongo.UpdateResult{MatchedCount: 0},
		aggregateCursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	badReq, _ := http.NewRequest(http.MethodPut, "/api/job-descriptions/id", bytes.NewBufferString("bad json"))
	badReq.Header.Set("Content-Type", "application/json")
	cBadJSON, wBadJSON := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/id", badReq)
	cBadJSON.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	UpdateJobDescription(cBadJSON)
	if wBadJSON.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad json, got %d", wBadJSON.Code)
	}

	reqBadURL := newJSONRequest(t, http.MethodPut, "/api/job-descriptions/id", map[string]interface{}{"source_url": "ftp://example.com/job"})
	cBadURL, wBadURL := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/id", reqBadURL)
	cBadURL.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	UpdateJobDescription(cBadURL)
	if wBadURL.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid source_url, got %d", wBadURL.Code)
	}

	reqBadCompany := newJSONRequest(t, http.MethodPut, "/api/job-descriptions/id", map[string]interface{}{"company_id": "bad"})
	cBadCompany, wBadCompany := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/id", reqBadCompany)
	cBadCompany.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	UpdateJobDescription(cBadCompany)
	if wBadCompany.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid company_id, got %d", wBadCompany.Code)
	}

	reqNotFound := newJSONRequest(t, http.MethodPut, "/api/job-descriptions/id", map[string]interface{}{"title": "x"})
	cNotFound, wNotFound := apptest.CreateGinTestContext(http.MethodPut, "/api/job-descriptions/id", reqNotFound)
	cNotFound.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	UpdateJobDescription(cNotFound)
	if wNotFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unmatched update, got %d", wNotFound.Code)
	}
}

func TestDeleteJobDescription_NotFound(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		deleteResult: &mongo.DeleteResult{DeletedCount: 0},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodDelete, "/api/job-descriptions/id", nil)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	DeleteJobDescription(c)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestDeleteJobDescription_InvalidIDAndSuccess(t *testing.T) {
	cBadID, wBadID := apptest.CreateGinTestContext(http.MethodDelete, "/api/job-descriptions/bad", nil)
	cBadID.Params = gin.Params{{Key: "id", Value: "bad-id"}}
	DeleteJobDescription(cBadID)
	if wBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d", wBadID.Code)
	}

	jobDescriptions := &mockMongoCollection{
		deleteResult: &mongo.DeleteResult{DeletedCount: 1},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodDelete, "/api/job-descriptions/id", nil)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	DeleteJobDescription(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestDeleteJobDescription_RemovesFromTopLists(t *testing.T) {
	jobID := primitive.NewObjectID()
	jobDescriptions := &mockMongoCollection{
		deleteResult: &mongo.DeleteResult{DeletedCount: 1},
	}
	topLists := &mockMongoCollection{
		updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"top-job-lists":    topLists,
	})
	defer cleanup()

	c, w := apptest.CreateGinTestContext(http.MethodDelete, "/api/job-descriptions/"+jobID.Hex(), nil)
	c.Set("userId", "user-42")
	c.Params = gin.Params{{Key: "id", Value: jobID.Hex()}}
	DeleteJobDescription(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	updateDoc, ok := topLists.lastUpdateDoc.(bson.M)
	if !ok {
		t.Fatalf("expected top-list update document, got %T", topLists.lastUpdateDoc)
	}
	pullDoc, ok := updateDoc["$pull"].(bson.M)
	if !ok {
		t.Fatalf("expected $pull document, got %#v", updateDoc)
	}
	entriesPull, ok := pullDoc["entries"].(bson.M)
	if !ok || entriesPull["job_id"] != jobID.Hex() {
		t.Fatalf("expected $pull entries.job_id=%s, got %#v", jobID.Hex(), updateDoc)
	}
	if pullDoc["job_ids"] != jobID.Hex() {
		t.Fatalf("expected legacy job_ids pull too, got %#v", updateDoc)
	}
}

func TestCheckJobDescription_Success_DefaultQueueAndPayload(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	t.Setenv("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME", "")

	var gotQueue string
	var gotPayload []byte
	restoreQueue := setQueuePushProviderForTest(func(_ context.Context, queueName string, payload []byte) error {
		gotQueue = queueName
		gotPayload = payload
		return nil
	})
	defer restoreQueue()

	jobID := primitive.NewObjectID().Hex()
	identityID := primitive.NewObjectID().Hex()
	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{"identity_id": identityID})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set("userId", "user-42")
	CheckJobDescription(c)

	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d: %s", w.Code, w.Body.String())
	}
	if gotQueue != "enrichment_retiring_jobs_queue" {
		t.Fatalf("expected default queue name, got %q", gotQueue)
	}
	var payload map[string]string
	if err := json.Unmarshal(gotPayload, &payload); err != nil {
		t.Fatalf("decode queued payload: %v", err)
	}
	if payload["job_id"] != jobID {
		t.Fatalf("expected queued payload to contain job_id=%s, got %#v", jobID, payload)
	}
	if payload["user_id"] != "user-42" {
		t.Fatalf("expected queued payload to contain user_id=user-42, got %#v", payload)
	}
	if payload["identity_id"] != identityID {
		t.Fatalf("expected queued payload to contain identity_id=%s, got %#v", identityID, payload)
	}
}

func TestCheckJobDescription_RequiresIdentityID(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	jobID := primitive.NewObjectID().Hex()

	// Missing identity_id
	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	CheckJobDescription(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing identity_id, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCheckJobDescription_InvalidIdentityID(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
	})
	defer cleanup()

	jobID := primitive.NewObjectID().Hex()

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{"identity_id": "not-a-valid-hex"})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	CheckJobDescription(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid identity_id, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCheckJobDescription_InvalidIDAndQueueFailure(t *testing.T) {
	cBadID, wBadID := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/bad/check", nil)
	cBadID.Params = gin.Params{{Key: "id", Value: "bad-id"}}
	CheckJobDescription(cBadID)
	if wBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d", wBadID.Code)
	}

	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	restoreQueue := setQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
		return errors.New("queue failed")
	})
	defer restoreQueue()

	identityID := primitive.NewObjectID().Hex()
	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{"identity_id": identityID})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	c.Set("userId", "user-42")
	CheckJobDescription(c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for queue failure, got %d", w.Code)
	}
}

func TestScoreJobDescription_QueueOverrideAndFailure(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	t.Setenv("JOB_SCORING_QUEUE_NAME", "custom_score_queue")

	var gotQueue string
	restoreQueue := setScoringQueuePushProviderForTest(func(_ context.Context, queueName string, _ []byte) error {
		gotQueue = queueName
		return errors.New("queue down")
	})
	defer restoreQueue()

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{"identity_id": primitive.NewObjectID().Hex()})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	c.Set("userId", "user-42")
	ScoreJobDescription(c)

	if gotQueue != "custom_score_queue" {
		t.Fatalf("expected env override queue name, got %q", gotQueue)
	}
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on queue error, got %d", w.Code)
	}
}

func TestScoreJobDescription_IncludesIdentityIDInQueuedPayload(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	var gotQueue string
	var gotPayload []byte
	restoreQueue := setScoringQueuePushProviderForTest(func(_ context.Context, queueName string, payload []byte) error {
		gotQueue = queueName
		gotPayload = payload
		return nil
	})
	defer restoreQueue()

	jobID := primitive.NewObjectID().Hex()
	identityID := primitive.NewObjectID().Hex()
	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{"identity_id": identityID})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", req)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set("userId", "user-1")
	ScoreJobDescription(c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if gotQueue != "job_scoring_queue" {
		t.Fatalf("expected default queue name, got %q", gotQueue)
	}

	var payload map[string]string
	if err := json.Unmarshal(gotPayload, &payload); err != nil {
		t.Fatalf("decode queued payload: %v", err)
	}
	if payload["job_id"] != jobID {
		t.Fatalf("expected queued payload to contain job_id=%s, got %#v", jobID, payload)
	}
	if payload["user_id"] != "user-1" {
		t.Fatalf("expected queued payload to contain user_id=user-1, got %#v", payload)
	}
	if payload["identity_id"] != identityID {
		t.Fatalf("expected queued payload to contain identity_id=%s, got %#v", identityID, payload)
	}
}

func TestScoreJobDescription_RequiresIdentityID(t *testing.T) {
	queueCalled := false
	restoreQueue := setScoringQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
		queueCalled = true
		return nil
	})
	defer restoreQueue()

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	ScoreJobDescription(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing identity_id, got %d", w.Code)
	}
	if queueCalled {
		t.Fatal("expected queue not to be called for missing identity_id")
	}
}

func TestScoreJobDescription_InvalidIdentityID(t *testing.T) {
	queueCalled := false
	restoreQueue := setScoringQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
		queueCalled = true
		return nil
	})
	defer restoreQueue()

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{"identity_id": "bad-id"})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	ScoreJobDescription(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid identity_id, got %d", w.Code)
	}
	if queueCalled {
		t.Fatal("expected queue not to be called for invalid identity_id")
	}
}

func TestScoreJobDescription_InvalidIDAndNotFound(t *testing.T) {
	cBadID, wBadID := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/bad/score", nil)
	cBadID.Params = gin.Params{{Key: "id", Value: "bad-id"}}
	ScoreJobDescription(cBadID)
	if wBadID.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid id, got %d", wBadID.Code)
	}

	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{err: errors.New("not found")},
		aggregateResults: []aggregateResult{
			{cursor: &mockMongoCursor{docs: []bson.M{{"_id": primitive.NewObjectID()}}}},
		},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	reqNotFound := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{"identity_id": primitive.NewObjectID().Hex()})
	cNotFound, wNotFound := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", reqNotFound)
	cNotFound.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	cNotFound.Set("userId", "user-42")
	ScoreJobDescription(cNotFound)

	if wNotFound.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when job is missing, got %d", wNotFound.Code)
	}
}

func TestStreamJobUpdates_WritesSSEEventAndHeaders(t *testing.T) {
	origHub := jobUpdateHub_
	jobUpdateHub_ = &jobUpdateHub{subscribers: make(map[int]jobUpdateSubscriber)}
	defer func() { jobUpdateHub_ = origHub }()

	// Prevent StreamJobUpdates from spawning the long-running Redis bridge loop.
	jobUpdateHub_.bridgeOnce.Do(func() {})

	req, err := http.NewRequest(http.MethodGet, "/api/job-descriptions/stream", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	req = req.WithContext(ctx)

	c, w := apptest.CreateGinTestContext(http.MethodGet, "/api/job-descriptions/stream", req)
	done := make(chan struct{})
	go func() {
		StreamJobUpdates(c)
		close(done)
	}()

	ok := waitUntil(500*time.Millisecond, func() bool {
		jobUpdateHub_.mu.RLock()
		defer jobUpdateHub_.mu.RUnlock()
		return len(jobUpdateHub_.subscribers) == 1
	})
	if !ok {
		t.Fatal("expected stream handler to subscribe")
	}

	PublishJobUpdateForTests(&models.JobUpdateEvent{JobId: "job-42"})
	time.Sleep(30 * time.Millisecond)

	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("expected text/event-stream content type, got %q", ct)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("stream handler did not terminate after context cancel")
	}

	if !bytes.Contains(w.Body.Bytes(), []byte("event: job-update")) {
		t.Fatalf("expected SSE event marker in response body, got %q", w.Body.String())
	}
}

func TestJobUpdateHub_SubscribePublishAndUnsubscribe(t *testing.T) {
	h := &jobUpdateHub{subscribers: make(map[int]jobUpdateSubscriber)}
	id, ch := h.subscribe()
	event := &models.JobUpdateEvent{
		JobId:         "job-1",
		WorkflowId:    "wf",
		WorkflowRunId: "run-1",
		EmittedAt:     timestamppb.New(time.Unix(1700000000, 0)),
	}
	h.publish(event)

	select {
	case got := <-ch:
		if got.GetJobId() != "job-1" {
			t.Fatalf("expected event job id job-1, got %q", got.GetJobId())
		}
		if got == event {
			t.Fatal("expected publish to clone event")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for published event")
	}

	h.unsubscribe(id)
	if len(h.subscribers) != 0 {
		t.Fatalf("expected no subscribers after unsubscribe, got %d", len(h.subscribers))
	}
}

func TestDecodeJobUpdateEvent_AcceptsWireTimestampAndRFC3339(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{
			name:    "seconds_nanos_object",
			payload: `{"job_id":"job-1","workflow_id":"enrichment_retiring_jobs","workflow_run_id":"run-1","emitted_at":{"seconds":1798398482,"nanos":123000000}}`,
		},
		{
			name:    "rfc3339_string",
			payload: `{"job_id":"job-1","workflow_id":"enrichment_retiring_jobs","workflow_run_id":"run-1","emitted_at":"2026-12-27T19:08:02.123Z"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			event, err := decodeJobUpdateEvent([]byte(tc.payload))
			if err != nil {
				t.Fatalf("decodeJobUpdateEvent: %v", err)
			}
			if event.GetJobId() != "job-1" {
				t.Fatalf("expected job id job-1, got %q", event.GetJobId())
			}
			if event.GetWorkflowId() != "enrichment_retiring_jobs" {
				t.Fatalf("expected workflow id enrichment_retiring_jobs, got %q", event.GetWorkflowId())
			}
			if event.GetWorkflowRunId() != "run-1" {
				t.Fatalf("expected workflow run id run-1, got %q", event.GetWorkflowRunId())
			}
			if event.GetEmittedAt() == nil {
				t.Fatal("expected emitted_at to be populated")
			}
		})
	}
}

func TestSetProviders_NilNoop(t *testing.T) {
	origMongo := getMongoClient
	origQueue := queuePush
	origScoringQueue := scoringQueuePush
	origSub := subscribeChannel
	defer func() {
		getMongoClient = origMongo
		queuePush = origQueue
		scoringQueuePush = origScoringQueue
		subscribeChannel = origSub
	}()

	SetMongoClientProvider(nil)
	SetQueuePushProvider(nil)
	SetScoringQueuePushProvider(nil)
	SetSubscribeChannelProvider(nil)

	if getMongoClient == nil || queuePush == nil || scoringQueuePush == nil || subscribeChannel == nil {
		t.Fatal("expected nil providers to be ignored")
	}
}

func TestResetJobUpdateStateForTests(t *testing.T) {
	origHub := jobUpdateHub_
	jobUpdateHub_ = &jobUpdateHub{subscribers: make(map[int]jobUpdateSubscriber)}
	defer func() { jobUpdateHub_ = origHub }()

	_, _ = jobUpdateHub_.subscribe()
	_, _ = jobUpdateHub_.subscribe()
	if len(jobUpdateHub_.subscribers) != 2 {
		t.Fatalf("expected two subscribers, got %d", len(jobUpdateHub_.subscribers))
	}

	ResetJobUpdateStateForTests()

	if len(jobUpdateHub_.subscribers) != 0 {
		t.Fatalf("expected subscribers to be cleared, got %d", len(jobUpdateHub_.subscribers))
	}
	if jobUpdateHub_.nextID != 0 {
		t.Fatalf("expected nextID reset to 0, got %d", jobUpdateHub_.nextID)
	}
}

type scopedMongoDB struct {
	collections map[string]MongoCollectionIface
}

func (m *scopedMongoDB) Collection(name string) MongoCollectionIface {
	if col, ok := m.collections[name]; ok {
		return col
	}
	return &mockMongoCollection{}
}

type scopedMongoClient struct {
	dbs map[string]*scopedMongoDB
}

func (m *scopedMongoClient) Database(name string) MongoDatabaseIface {
	if database, ok := m.dbs[name]; ok {
		return database
	}
	return &scopedMongoDB{collections: map[string]MongoCollectionIface{}}
}

func TestScoreAndCheckRequireOwnedIdentity(t *testing.T) {
	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
	ownedIdentities := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
	missingIdentities := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{err: mongo.ErrNoDocuments},
	}
	errorIdentities := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{err: errors.New("mongo unavailable")},
	}

	client := &scopedMongoClient{dbs: map[string]*scopedMongoDB{
		db.GetDatabaseName("job-descriptions", ""): {
			collections: map[string]MongoCollectionIface{"job-descriptions": jobDescriptions},
		},
		db.GetDatabaseName("identities", "user-a"): {
			collections: map[string]MongoCollectionIface{"identities": ownedIdentities},
		},
		db.GetDatabaseName("identities", "user-b"): {
			collections: map[string]MongoCollectionIface{"identities": missingIdentities},
		},
		db.GetDatabaseName("identities", "user-error"): {
			collections: map[string]MongoCollectionIface{"identities": errorIdentities},
		},
	}}
	origClient := getMongoClient
	SetMongoClientProvider(func() MongoClientIface { return client })
	defer func() { getMongoClient = origClient }()

	queueCalls := 0
	restoreScoring := setScoringQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
		queueCalls++
		return nil
	})
	defer restoreScoring()
	restoreRetiring := setQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
		queueCalls++
		return nil
	})
	defer restoreRetiring()

	jobID := primitive.NewObjectID().Hex()
	identityID := primitive.NewObjectID().Hex()

	callScore := func(userID string) *httptest.ResponseRecorder {
		req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/score", map[string]string{"identity_id": identityID})
		c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/score", req)
		c.Params = gin.Params{{Key: "id", Value: jobID}}
		if userID != "" {
			c.Set("userId", userID)
		}
		ScoreJobDescription(c)
		return w
	}
	callCheck := func(userID string) *httptest.ResponseRecorder {
		req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{"identity_id": identityID})
		c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
		c.Params = gin.Params{{Key: "id", Value: jobID}}
		if userID != "" {
			c.Set("userId", userID)
		}
		CheckJobDescription(c)
		return w
	}

	if w := callScore("user-a"); w.Code != http.StatusOK {
		t.Fatalf("expected owned score request 200, got %d: %s", w.Code, w.Body.String())
	}
	if queueCalls != 1 {
		t.Fatalf("expected 1 queue call after owned score, got %d", queueCalls)
	}
	if w := callScore("user-b"); w.Code != http.StatusNotFound {
		t.Fatalf("expected cross-tenant score request 404, got %d: %s", w.Code, w.Body.String())
	}
	if w := callScore(""); w.Code != http.StatusNotFound {
		t.Fatalf("expected unauthenticated score request 404, got %d", w.Code)
	}
	if w := callScore("user-error"); w.Code != http.StatusInternalServerError {
		t.Fatalf("expected ownership lookup error 500, got %d", w.Code)
	}
	if queueCalls != 1 {
		t.Fatalf("expected denied/error score requests not to enqueue, got %d calls", queueCalls)
	}

	if w := callCheck("user-a"); w.Code != http.StatusAccepted {
		t.Fatalf("expected owned check request 202, got %d: %s", w.Code, w.Body.String())
	}
	if queueCalls != 2 {
		t.Fatalf("expected 2 queue calls after owned check, got %d", queueCalls)
	}
	if w := callCheck("user-b"); w.Code != http.StatusNotFound {
		t.Fatalf("expected cross-tenant check request 404, got %d: %s", w.Code, w.Body.String())
	}
	if w := callCheck(""); w.Code != http.StatusNotFound {
		t.Fatalf("expected unauthenticated check request 404, got %d", w.Code)
	}
	if w := callCheck("user-error"); w.Code != http.StatusInternalServerError {
		t.Fatalf("expected ownership lookup error 500, got %d", w.Code)
	}
	if queueCalls != 2 {
		t.Fatalf("expected denied/error check requests not to enqueue, got %d calls", queueCalls)
	}
}
