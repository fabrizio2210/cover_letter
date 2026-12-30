package settings

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeMongoClient struct {
	collections map[string]*fakeMongoCollection
}

func newFakeMongoClient() *fakeMongoClient {
	return &fakeMongoClient{collections: make(map[string]*fakeMongoCollection)}
}

func (f *fakeMongoClient) Database(name string) MongoDatabaseIface {
	collection, ok := f.collections[name]
	if !ok {
		collection = &fakeMongoCollection{docs: make(map[string]bson.M)}
		f.collections[name] = collection
	}
	return &fakeMongoDatabase{collection: collection}
}

func (f *fakeMongoClient) collection(dbName string) *fakeMongoCollection {
	if _, ok := f.collections[dbName]; !ok {
		f.Database(dbName)
	}
	return f.collections[dbName]
}

type fakeMongoDatabase struct {
	collection *fakeMongoCollection
}

func (f *fakeMongoDatabase) Collection(string) MongoCollectionIface {
	return f.collection
}

type fakeMongoCollection struct {
	docs         map[string]bson.M
	findErr      error
	updateErr    error
	beforeUpdate func(filter interface{}, update interface{})
	findCalls    int
	writeCalls   int
}

func (f *fakeMongoCollection) FindOne(_ context.Context, filter interface{}) MongoSingleResultIface {
	f.findCalls++
	if f.findErr != nil {
		return &fakeMongoSingleResult{err: f.findErr}
	}
	documentID := filterDocumentID(filter)
	doc, ok := f.docs[documentID]
	if !ok {
		return &fakeMongoSingleResult{err: mongo.ErrNoDocuments}
	}
	return &fakeMongoSingleResult{doc: doc}
}

func (f *fakeMongoCollection) UpdateOne(_ context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	f.writeCalls++
	if f.beforeUpdate != nil {
		f.beforeUpdate(filter, update)
	}
	if f.updateErr != nil {
		return nil, f.updateErr
	}

	documentID := filterDocumentID(filter)
	doc, exists := f.docs[documentID]
	upsert := len(opts) > 0 && opts[0] != nil && opts[0].Upsert != nil && *opts[0].Upsert

	if exists && !matchesFilter(doc, filter) {
		return &mongo.UpdateResult{MatchedCount: 0}, nil
	}
	if !exists {
		if !upsert {
			return &mongo.UpdateResult{MatchedCount: 0}, nil
		}
		doc = bson.M{"_id": documentID}
		f.docs[documentID] = doc
	}

	updateDoc, ok := update.(bson.M)
	if !ok {
		return nil, errors.New("unsupported update type")
	}
	if set, ok := updateDoc["$set"].(bson.M); ok {
		for key, value := range set {
			doc[key] = value
		}
	}
	if !exists {
		if setOnInsert, ok := updateDoc["$setOnInsert"].(bson.M); ok {
			for key, value := range setOnInsert {
				doc[key] = value
			}
		}
	}
	if unset, ok := updateDoc["$unset"].(bson.M); ok {
		for key := range unset {
			delete(doc, key)
		}
	}

	if exists {
		return &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1}, nil
	}
	return &mongo.UpdateResult{MatchedCount: 0, ModifiedCount: 0, UpsertedCount: 1}, nil
}

type fakeMongoSingleResult struct {
	doc bson.M
	err error
}

func (f *fakeMongoSingleResult) Decode(v interface{}) error {
	if f.err != nil {
		return f.err
	}
	raw, err := bson.Marshal(f.doc)
	if err != nil {
		return err
	}
	return bson.Unmarshal(raw, v)
}

func matchesFilter(doc bson.M, filter interface{}) bool {
	values, ok := filter.(bson.M)
	if !ok {
		return true
	}
	for key, expected := range values {
		if doc[key] != expected {
			return false
		}
	}
	return true
}

func filterDocumentID(filter interface{}) string {
	switch value := filter.(type) {
	case bson.M:
		if id, ok := value["_id"].(string); ok {
			return id
		}
	case bson.D:
		for _, element := range value {
			if element.Key == "_id" {
				if id, ok := element.Value.(string); ok {
					return id
				}
			}
		}
	}
	return ""
}

func setupSettingsTest(t *testing.T) (*fakeMongoClient, time.Time) {
	t.Helper()

	originalClient := getMongoClient
	originalNow := nowFunc
	client := newFakeMongoClient()
	now := time.Date(2026, 12, 30, 10, 30, 0, 0, time.UTC)

	getMongoClient = func() MongoClientIface { return client }
	nowFunc = func() time.Time { return now }

	t.Cleanup(func() {
		getMongoClient = originalClient
		nowFunc = originalNow
	})

	return client, now
}

func newSettingsContext(t *testing.T, method string, body string, userID string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()

	request := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	c, recorder := apitesting.CreateGinTestContext(method, "/api/settings", request)
	if userID != "" {
		c.Set("userId", userID)
	}
	return c, recorder
}

func decodeBody(t *testing.T, recorder *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()

	var body map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response body %q: %v", recorder.Body.String(), err)
	}
	return body
}

func seedSettings(collection *fakeMongoCollection, now time.Time, email string, verified bool) {
	createdAt := timestamppb.New(now.Add(-time.Hour))
	updatedAt := timestamppb.New(now.Add(-time.Minute))
	doc := bson.M{
		"_id":            settingsDocumentID,
		"email":          email,
		"email_verified": verified,
		"created_at":     createdAt,
		"updated_at":     updatedAt,
	}
	if verified {
		doc["email_verified_at"] = timestamppb.New(now.Add(-30 * time.Minute))
	}
	collection.docs[settingsDocumentID] = doc
}

func TestGetSettingsReturnsDefaultsWithoutWriting(t *testing.T) {
	client, _ := setupSettingsTest(t)

	c, recorder := newSettingsContext(t, http.MethodGet, "", "user-a")
	GetSettings(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}
	body := decodeBody(t, recorder)
	if body["email"] != "" {
		t.Fatalf("expected empty email, got %#v", body["email"])
	}
	if body["email_verified"] != false {
		t.Fatalf("expected email_verified false, got %#v", body["email_verified"])
	}
	for _, key := range []string{"email_verified_at", "created_at", "updated_at"} {
		if value, ok := body[key]; !ok || value != nil {
			t.Fatalf("expected %s to be present and null, got %#v (present=%v)", key, value, ok)
		}
	}

	collection := client.collection("cover_letter_user-a")
	if collection.writeCalls != 0 {
		t.Fatalf("expected GET not to write, got %d writes", collection.writeCalls)
	}
	if len(collection.docs) != 0 {
		t.Fatalf("expected no document to be created, got %d", len(collection.docs))
	}
}

func TestGetSettingsReturnsStoredSettings(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", true)

	c, recorder := newSettingsContext(t, http.MethodGet, "", "user-a")
	GetSettings(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}
	body := decodeBody(t, recorder)
	if body["email"] != "owner@example.com" || body["email_verified"] != true {
		t.Fatalf("unexpected settings response: %#v", body)
	}
	if body["email_verified_at"] == nil || body["created_at"] == nil || body["updated_at"] == nil {
		t.Fatalf("expected timestamps in response, got %#v", body)
	}
}

func TestSetEmailCreatesSettings(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")

	c, recorder := newSettingsContext(t, http.MethodPut, `{"email":"  Owner@Example.COM  "}`, "user-a")
	SetEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := decodeBody(t, recorder)
	if body["email"] != "owner@example.com" {
		t.Fatalf("expected normalized email, got %#v", body["email"])
	}
	if body["email_verified"] != false || body["email_verified_at"] != nil {
		t.Fatalf("expected new email to be unverified, got %#v", body)
	}
	if _, ok := body["created_at"]; !ok {
		t.Fatal("expected created_at in response")
	}
	if _, ok := body["updated_at"]; !ok {
		t.Fatal("expected updated_at in response")
	}

	doc := collection.docs[settingsDocumentID]
	if doc == nil {
		t.Fatal("expected settings document to be created")
	}
	createdAt, ok := doc["created_at"].(*timestamppb.Timestamp)
	if !ok || !createdAt.AsTime().Equal(now) {
		t.Fatalf("unexpected created_at: %#v", doc["created_at"])
	}
	if _, exists := doc["email_verified_at"]; exists {
		t.Fatal("expected email_verified_at not to be stored")
	}
}

func TestSetEmailPreservesVerificationForSameAddress(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", true)
	before := collection.docs[settingsDocumentID]

	c, recorder := newSettingsContext(t, http.MethodPut, `{"email":"OWNER@example.com"}`, "user-a")
	SetEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := decodeBody(t, recorder)
	if body["email_verified"] != true || body["email_verified_at"] == nil {
		t.Fatalf("expected verification to be preserved, got %#v", body)
	}
	if collection.writeCalls != 0 {
		t.Fatalf("expected same-email save to be a no-op, got %d writes", collection.writeCalls)
	}
	after := collection.docs[settingsDocumentID]
	if before["updated_at"] != after["updated_at"] || before["created_at"] != after["created_at"] {
		t.Fatal("expected timestamps to be unchanged for a same-email save")
	}
}

func TestSetEmailChangeResetsVerification(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", true)
	createdAt := collection.docs[settingsDocumentID]["created_at"]

	c, recorder := newSettingsContext(t, http.MethodPut, `{"email":"new@example.com"}`, "user-a")
	SetEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := decodeBody(t, recorder)
	if body["email"] != "new@example.com" {
		t.Fatalf("expected updated email, got %#v", body["email"])
	}
	if body["email_verified"] != false || body["email_verified_at"] != nil {
		t.Fatalf("expected verification to be reset, got %#v", body)
	}

	doc := collection.docs[settingsDocumentID]
	if _, exists := doc["email_verified_at"]; exists {
		t.Fatal("expected email_verified_at to be removed")
	}
	if doc["created_at"] != createdAt {
		t.Fatal("expected created_at to be preserved")
	}
	updatedAt, ok := doc["updated_at"].(*timestamppb.Timestamp)
	if !ok || !updatedAt.AsTime().Equal(now) {
		t.Fatalf("unexpected updated_at: %#v", doc["updated_at"])
	}
}

func TestSetEmailIgnoresClientManagedFields(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")

	body := `{
		"email":"owner@example.com",
		"email_verified":true,
		"email_verified_at":{"seconds":1},
		"created_at":{"seconds":1},
		"updated_at":{"seconds":1}
	}`
	c, recorder := newSettingsContext(t, http.MethodPut, body, "user-a")
	SetEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	response := decodeBody(t, recorder)
	if response["email_verified"] != false || response["email_verified_at"] != nil {
		t.Fatalf("expected client verification fields to be ignored, got %#v", response)
	}
	doc := collection.docs[settingsDocumentID]
	if doc["email_verified"] != false {
		t.Fatalf("expected stored verification false, got %#v", doc["email_verified"])
	}
	updatedAt, ok := doc["updated_at"].(*timestamppb.Timestamp)
	if !ok || !updatedAt.AsTime().Equal(now) {
		t.Fatalf("expected server timestamp, got %#v", doc["updated_at"])
	}
}

func TestSetEmailRejectsInvalidAddresses(t *testing.T) {
	longLocal := strings.Repeat("a", 65) + "@example.com"
	longAddress := strings.Repeat("a", 60) + "@" + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + "." + strings.Repeat("d", 60) + "." + strings.Repeat("e", 20) + ".com"

	tests := []struct {
		name string
		body string
	}{
		{name: "missing field", body: `{}`},
		{name: "empty", body: `{"email":""}`},
		{name: "whitespace", body: `{"email":"   "}`},
		{name: "malformed", body: `{"email":"not-an-email"}`},
		{name: "display name", body: `{"email":"Owner <owner@example.com>"}`},
		{name: "multiple addresses", body: `{"email":"one@example.com,two@example.com"}`},
		{name: "local part too long", body: `{"email":"` + longLocal + `"}`},
		{name: "address too long", body: `{"email":"` + longAddress + `"}`},
		{name: "malformed json", body: `{"email":`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, _ := setupSettingsTest(t)
			collection := client.collection("cover_letter_user-a")

			c, recorder := newSettingsContext(t, http.MethodPut, test.body, "user-a")
			SetEmail(c)

			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", recorder.Code, recorder.Body.String())
			}
			if collection.writeCalls != 0 || len(collection.docs) != 0 {
				t.Fatalf("expected invalid input not to write, got writes=%d docs=%d", collection.writeCalls, len(collection.docs))
			}
		})
	}
}

func TestSetEmailAcceptsSubaddressAndMultiLabelDomain(t *testing.T) {
	client, _ := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")

	c, recorder := newSettingsContext(t, http.MethodPut, `{"email":"Owner+Jobs@Example.co.uk"}`, "user-a")
	SetEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if collection.docs[settingsDocumentID]["email"] != "owner+jobs@example.co.uk" {
		t.Fatalf("unexpected stored email: %#v", collection.docs[settingsDocumentID]["email"])
	}
}

func TestDeleteEmailResetsVerification(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", true)
	createdAt := collection.docs[settingsDocumentID]["created_at"]

	c, recorder := newSettingsContext(t, http.MethodDelete, "", "user-a")
	DeleteEmail(c)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	body := decodeBody(t, recorder)
	if body["email"] != "" || body["email_verified"] != false || body["email_verified_at"] != nil {
		t.Fatalf("expected email and verification to be cleared, got %#v", body)
	}

	doc := collection.docs[settingsDocumentID]
	if doc == nil {
		t.Fatal("expected singleton settings document to remain")
	}
	if doc["created_at"] != createdAt {
		t.Fatal("expected created_at to be preserved")
	}
	updatedAt, ok := doc["updated_at"].(*timestamppb.Timestamp)
	if !ok || !updatedAt.AsTime().Equal(now) {
		t.Fatalf("unexpected updated_at: %#v", doc["updated_at"])
	}
}

func TestDeleteEmailIsIdempotent(t *testing.T) {
	t.Run("missing document", func(t *testing.T) {
		client, _ := setupSettingsTest(t)
		collection := client.collection("cover_letter_user-a")

		c, recorder := newSettingsContext(t, http.MethodDelete, "", "user-a")
		DeleteEmail(c)

		if recorder.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", recorder.Code)
		}
		body := decodeBody(t, recorder)
		if body["email"] != "" || body["email_verified"] != false {
			t.Fatalf("expected default settings, got %#v", body)
		}
		if collection.writeCalls != 0 || len(collection.docs) != 0 {
			t.Fatalf("expected missing document not to be created, got writes=%d docs=%d", collection.writeCalls, len(collection.docs))
		}
	})

	t.Run("already empty", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		collection := client.collection("cover_letter_user-a")
		seedSettings(collection, now, "", false)

		c, recorder := newSettingsContext(t, http.MethodDelete, "", "user-a")
		DeleteEmail(c)

		if recorder.Code != http.StatusOK {
			t.Fatalf("expected status 200, got %d", recorder.Code)
		}
		if collection.writeCalls != 0 {
			t.Fatalf("expected already-empty settings not to be written, got %d writes", collection.writeCalls)
		}
	})
}

func TestSettingsEndpointsRequireUserContext(t *testing.T) {
	tests := []struct {
		name   string
		method string
		body   string
		call   func(*gin.Context)
	}{
		{name: "get", method: http.MethodGet, call: GetSettings},
		{name: "set email", method: http.MethodPut, body: `{"email":"owner@example.com"}`, call: SetEmail},
		{name: "delete email", method: http.MethodDelete, call: DeleteEmail},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, _ := setupSettingsTest(t)

			c, recorder := newSettingsContext(t, test.method, test.body, "")
			test.call(c)

			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("expected status 401, got %d", recorder.Code)
			}
			if len(client.collections) != 0 {
				t.Fatalf("expected no database access without user context, got %#v", client.collections)
			}
		})
	}
}

func TestSettingsAreScopedToAuthenticatedUser(t *testing.T) {
	client, _ := setupSettingsTest(t)

	setContext, setRecorder := newSettingsContext(t, http.MethodPut, `{"email":"a@example.com"}`, "user-a")
	SetEmail(setContext)
	if setRecorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 for user-a, got %d", setRecorder.Code)
	}

	getContext, getRecorder := newSettingsContext(t, http.MethodGet, "", "user-b")
	GetSettings(getContext)
	if getRecorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 for user-b, got %d", getRecorder.Code)
	}
	if body := decodeBody(t, getRecorder); body["email"] != "" {
		t.Fatalf("expected user-b to see defaults, got %#v", body)
	}

	if client.collection("cover_letter_user-a").docs[settingsDocumentID]["email"] != "a@example.com" {
		t.Fatal("expected user-a settings to be stored in user-a database")
	}
	if client.collection("cover_letter_user-b").docs[settingsDocumentID] != nil {
		t.Fatal("expected user-b settings not to be shared with user-a")
	}
}

func TestSettingsStorageErrorsReturnInternalServerError(t *testing.T) {
	t.Run("get", func(t *testing.T) {
		client, _ := setupSettingsTest(t)
		client.Database("cover_letter_user-a")
		client.collection("cover_letter_user-a").findErr = errors.New("mongo unavailable")

		c, recorder := newSettingsContext(t, http.MethodGet, "", "user-a")
		GetSettings(c)

		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("expected status 500, got %d", recorder.Code)
		}
	})

	t.Run("set email", func(t *testing.T) {
		client, _ := setupSettingsTest(t)
		client.Database("cover_letter_user-a")
		client.collection("cover_letter_user-a").updateErr = errors.New("mongo unavailable")

		c, recorder := newSettingsContext(t, http.MethodPut, `{"email":"owner@example.com"}`, "user-a")
		SetEmail(c)

		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("expected status 500, got %d", recorder.Code)
		}
	})

	t.Run("delete email", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		collection := client.collection("cover_letter_user-a")
		seedSettings(collection, now, "owner@example.com", false)
		collection.updateErr = errors.New("mongo unavailable")

		c, recorder := newSettingsContext(t, http.MethodDelete, "", "user-a")
		DeleteEmail(c)

		if recorder.Code != http.StatusInternalServerError {
			t.Fatalf("expected status 500, got %d", recorder.Code)
		}
	})
}
