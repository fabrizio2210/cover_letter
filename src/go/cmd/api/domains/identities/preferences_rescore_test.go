package identities

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

func stalePreferenceFixture(t *testing.T, docCount int) (string, *fakeMongoCollection, *fakeMongoCollection) {
	t.Helper()
	identityID := primitive.NewObjectID().Hex()
	identObjID, _ := primitive.ObjectIDFromHex(identityID)
	identCol := &fakeMongoCollection{
		singleResult: &fakeMongoSingleResult{doc: bson.M{
			"_id": identObjID,
			"preferences": bson.A{
				bson.M{"key": "remote", "guidance": "Old guidance", "weight": float64(1), "enabled": true},
			},
		}},
		updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1},
	}
	docs := make([]bson.M, 0, docCount)
	for i := 0; i < docCount; i++ {
		docs = append(docs, bson.M{
			"_id":         primitive.NewObjectID(),
			"job_id":      "job-" + string(rune('a'+i)),
			"identity_id": identityID,
			"preference_scores": bson.A{
				bson.M{"preference_key": "remote", "preference_guidance": "Old guidance", "preference_weight": float64(1), "score": int32(3)},
			},
			"weighted_score": float64(3),
		})
	}
	scoreCol := &fakeMongoCollection{
		cursor:       &fakeMongoCursor{docs: docs},
		updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1},
	}
	withFakeMongoMultiCollection(t, map[string]MongoCollectionIface{
		"identities":            identCol,
		"job-preference-scores": scoreCol,
	})
	return identityID, identCol, scoreCol
}

func performPreferenceUpdate(id string, body string) (*gin.Context, *httptest.ResponseRecorder) {
	req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/preferences", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/preferences", req)
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	UpdateIdentityPreferences(ctx)
	return ctx, rec
}

func TestUpdateIdentityPreferences_RescoreThrottleDeniedReturns429(t *testing.T) {
	identityID, identCol, scoreCol := stalePreferenceFixture(t, 1)
	guardCalls := withFakeRescoreGuard(t, preferenceRescoreReservation{
		Allowed:    false,
		RetryAfter: 42 * time.Second,
	}, nil)
	queueCalls := withFakeQueuePush(t)

	_, rec := performPreferenceUpdate(identityID, `{"preferences":[{"key":"remote","weight":1,"enabled":true,"guidance":"New guidance"}]}`)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "42" {
		t.Fatalf("expected Retry-After=42, got %q", rec.Header().Get("Retry-After"))
	}
	payload := decodeResponseMap(t, rec.Body.Bytes())
	if payload["error"] != "Preference rescoring is temporarily rate limited" {
		t.Fatalf("unexpected error: %#v", payload)
	}
	if payload["retry_after_seconds"] != float64(42) {
		t.Fatalf("unexpected retry_after_seconds: %#v", payload["retry_after_seconds"])
	}
	if len(identCol.updateCalls) != 0 {
		t.Fatalf("expected no identity write on throttle rejection, got %d", len(identCol.updateCalls))
	}
	if len(scoreCol.updateCalls) != 0 {
		t.Fatalf("expected no score writes on throttle rejection, got %d", len(scoreCol.updateCalls))
	}
	if len(*queueCalls) != 0 {
		t.Fatalf("expected no queue pushes on throttle rejection, got %d", len(*queueCalls))
	}
	if len(*guardCalls) != 1 || (*guardCalls)[0].requested != 1 {
		t.Fatalf("unexpected guard calls: %#v", *guardCalls)
	}
}

func TestUpdateIdentityPreferences_RescoreThrottleFailOpenOnRedisError(t *testing.T) {
	identityID, _, scoreCol := stalePreferenceFixture(t, 1)
	withFakeRescoreGuard(t, preferenceRescoreReservation{}, errors.New("redis down"))
	queueCalls := withFakeQueuePush(t)

	_, rec := performPreferenceUpdate(identityID, `{"preferences":[{"key":"remote","weight":1,"enabled":true,"guidance":"New guidance"}]}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(scoreCol.updateCalls) != 1 {
		t.Fatalf("expected score doc update, got %d", len(scoreCol.updateCalls))
	}
	if len(*queueCalls) != 1 {
		t.Fatalf("expected rescore enqueue while failing open, got %d", len(*queueCalls))
	}
}

func TestUpdateIdentityPreferences_RescorePerUpdateCapLeavesRemainingDocs(t *testing.T) {
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE", "2")
	identityID, _, scoreCol := stalePreferenceFixture(t, 3)
	guardCalls := withFakeRescoreGuard(t, preferenceRescoreReservation{
		Allowed:     true,
		AllowedJobs: 2,
	}, nil)
	queueCalls := withFakeQueuePush(t)

	_, rec := performPreferenceUpdate(identityID, `{"preferences":[{"key":"remote","weight":1,"enabled":true,"guidance":"New guidance"}]}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(*guardCalls) != 1 || (*guardCalls)[0].requested != 2 {
		t.Fatalf("expected guard request capped to 2, got %#v", *guardCalls)
	}
	if len(scoreCol.updateCalls) != 2 {
		t.Fatalf("expected 2 score doc updates, got %d", len(scoreCol.updateCalls))
	}
	if len(*queueCalls) != 2 {
		t.Fatalf("expected 2 queue pushes, got %d", len(*queueCalls))
	}
}

func TestUpdateIdentityPreferences_WeightOnlyChangeSkipsRescoreGuard(t *testing.T) {
	identityID := primitive.NewObjectID().Hex()
	identObjID, _ := primitive.ObjectIDFromHex(identityID)
	identCol := &fakeMongoCollection{
		singleResult: &fakeMongoSingleResult{doc: bson.M{
			"_id": identObjID,
			"preferences": bson.A{
				bson.M{"key": "remote", "guidance": "Remote work", "weight": float64(1), "enabled": true},
			},
		}},
		updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1},
	}
	scoreCol := &fakeMongoCollection{
		cursor: &fakeMongoCursor{docs: []bson.M{{
			"_id":         primitive.NewObjectID(),
			"job_id":      "job-weight",
			"identity_id": identityID,
			"preference_scores": bson.A{
				bson.M{"preference_key": "remote", "preference_guidance": "Remote work", "preference_weight": float64(1), "score": int32(4)},
			},
			"weighted_score": float64(4),
		}}},
		updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1},
	}
	withFakeMongoMultiCollection(t, map[string]MongoCollectionIface{
		"identities":            identCol,
		"job-preference-scores": scoreCol,
	})
	guardCalls := withFakeRescoreGuard(t, preferenceRescoreReservation{Allowed: false}, nil)
	queueCalls := withFakeQueuePush(t)

	_, rec := performPreferenceUpdate(identityID, `{"preferences":[{"key":"remote","weight":3,"enabled":true,"guidance":"Remote work"}]}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(*guardCalls) != 0 {
		t.Fatalf("expected no rescore guard calls, got %#v", *guardCalls)
	}
	if len(*queueCalls) != 0 {
		t.Fatalf("expected no queue pushes, got %d", len(*queueCalls))
	}
	if len(scoreCol.updateCalls) != 1 {
		t.Fatalf("expected score doc weight update, got %d", len(scoreCol.updateCalls))
	}
}
