package identities

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

func TestResolveMaxIdentitiesPerUser(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{name: "default", raw: "", want: defaultMaxIdentitiesPerUser},
		{name: "configured", raw: "5", want: 5},
		{name: "invalid", raw: "abc", want: defaultMaxIdentitiesPerUser},
		{name: "zero", raw: "0", want: defaultMaxIdentitiesPerUser},
		{name: "negative", raw: "-1", want: defaultMaxIdentitiesPerUser},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MAX_IDENTITIES_PER_USER", tc.raw)
			if got := resolveMaxIdentitiesPerUser(); got != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, got)
			}
		})
	}
}

func TestCreateIdentity_RejectsInvalidFields(t *testing.T) {
	tooLongName := strings.Repeat("a", maxIdentityNameLen+1)
	tooLongDescription := strings.Repeat("d", maxIdentityDescriptionLen+1)
	tooLongRole := strings.Repeat("r", maxIdentityRoleLen+1)

	tooManyRoles := make([]string, maxIdentityRoles+1)
	for i := range tooManyRoles {
		tooManyRoles[i] = "backend"
	}
	tooManyRolesJSON := `[`
	for i, role := range tooManyRoles {
		if i > 0 {
			tooManyRolesJSON += ","
		}
		tooManyRolesJSON += `"` + role + `"`
	}
	tooManyRolesJSON += `]`

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "missing name", body: `{}`, wantErr: "Identity name is required"},
		{name: "blank name", body: `{"name":"   "}`, wantErr: "Identity name is required"},
		{name: "long name", body: `{"name":"` + tooLongName + `"}`, wantErr: "Identity name must be at most 100 characters"},
		{name: "long description", body: `{"name":"Profile","description":"` + tooLongDescription + `"}`, wantErr: "Identity description must be at most 4000 characters"},
		{name: "too many roles", body: `{"name":"Profile","roles":` + tooManyRolesJSON + `}`, wantErr: "Maximum of 15 roles allowed"},
		{name: "short role", body: `{"name":"Profile","roles":["a"]}`, wantErr: "Each role must be between 2 and 80 characters"},
		{name: "long role", body: `{"name":"Profile","roles":["` + tooLongRole + `"]}`, wantErr: "Each role must be between 2 and 80 characters"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			col := &fakeMongoCollection{}
			withFakeMongo(t, col)
			req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
			ctx.Set("userId", "user-1")

			CreateIdentity(ctx)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
			}
			payload := decodeResponseMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantErr {
				t.Fatalf("expected error %q, got %#v", tc.wantErr, payload["error"])
			}
			if col.countCalls != 0 {
				t.Fatalf("expected no count call for invalid payload, got %d", col.countCalls)
			}
			if col.insertDoc != nil {
				t.Fatalf("expected no insert for invalid payload, got %#v", col.insertDoc)
			}
		})
	}
}

func TestCreateIdentity_WhitelistsFieldsAndNormalizes(t *testing.T) {
	col := &fakeMongoCollection{
		insertedID:   primitive.NewObjectID(),
		singleResult: &fakeMongoSingleResult{err: mongo.ErrNoDocuments},
	}
	withFakeMongo(t, col)
	body := `{
		"identity": "client-supplied-slug",
		"name": "  Senior Engineer  ",
		"description": "About me",
		"roles": [" Backend ", "backend", "Platform Engineer"],
		"scheduled_crawl_enabled": false,
		"preferences": [{"key": "remote", "guidance": "Remote", "weight": 2, "enabled": true}],
		"_id": "client-id",
		"id": "client-id",
		"field": "legacy"
	}`
	req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
	ctx.Set("userId", "user-1")

	CreateIdentity(ctx)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if col.countCalls != 1 {
		t.Fatalf("expected one count call, got %d", col.countCalls)
	}
	inserted, ok := col.insertDoc.(*models.Identity)
	if !ok {
		t.Fatalf("expected inserted models.Identity, got %T", col.insertDoc)
	}
	if inserted.Id != "" || inserted.Identity != "" {
		t.Fatalf("expected client ids and legacy identity ignored, got %#v", inserted)
	}
	if inserted.Name != "Senior Engineer" {
		t.Fatalf("expected trimmed name, got %q", inserted.Name)
	}
	if inserted.Description != "About me" {
		t.Fatalf("unexpected description %q", inserted.Description)
	}
	if len(inserted.Roles) != 2 || inserted.Roles[0] != "Backend" || inserted.Roles[1] != "Platform Engineer" {
		t.Fatalf("unexpected normalized roles: %#v", inserted.Roles)
	}
	if inserted.ScheduledCrawlEnabled == nil || *inserted.ScheduledCrawlEnabled != false {
		t.Fatalf("expected scheduled_crawl_enabled=false, got %#v", inserted.ScheduledCrawlEnabled)
	}
	if len(inserted.Preferences) != 0 {
		t.Fatalf("expected preferences ignored on create, got %#v", inserted.Preferences)
	}
}

func TestCreateIdentity_ScheduledCrawlOmittedRemainsUnset(t *testing.T) {
	col := &fakeMongoCollection{
		insertedID:   primitive.NewObjectID(),
		singleResult: &fakeMongoSingleResult{err: mongo.ErrNoDocuments},
	}
	withFakeMongo(t, col)
	req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(`{"name":"Profile"}`))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
	ctx.Set("userId", "user-1")

	CreateIdentity(ctx)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}
	inserted := col.insertDoc.(*models.Identity)
	if inserted.ScheduledCrawlEnabled != nil {
		t.Fatalf("expected omitted scheduled_crawl_enabled to remain nil, got %#v", inserted.ScheduledCrawlEnabled)
	}
}

func TestCreateIdentity_QuotaEnforcement(t *testing.T) {
	t.Run("at limit returns conflict", func(t *testing.T) {
		t.Setenv("MAX_IDENTITIES_PER_USER", "3")
		col := &fakeMongoCollection{countResult: 3}
		withFakeMongo(t, col)
		req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(`{"name":"Profile"}`))
		req.Header.Set("Content-Type", "application/json")
		ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
		ctx.Set("userId", "user-1")

		CreateIdentity(ctx)

		if rec.Code != http.StatusConflict {
			t.Fatalf("expected status 409, got %d: %s", rec.Code, rec.Body.String())
		}
		payload := decodeResponseMap(t, rec.Body.Bytes())
		if payload["error"] != "Maximum of 3 identities reached" {
			t.Fatalf("unexpected error: %#v", payload)
		}
		if col.insertDoc != nil {
			t.Fatalf("expected no insert at quota, got %#v", col.insertDoc)
		}
	})

	t.Run("count error returns internal error", func(t *testing.T) {
		col := &fakeMongoCollection{countErr: errors.New("count failed")}
		withFakeMongo(t, col)
		req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(`{"name":"Profile"}`))
		req.Header.Set("Content-Type", "application/json")
		ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
		ctx.Set("userId", "user-1")

		CreateIdentity(ctx)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected status 500, got %d: %s", rec.Code, rec.Body.String())
		}
		payload := decodeResponseMap(t, rec.Body.Bytes())
		if payload["error"] != "Failed to count identities" {
			t.Fatalf("unexpected error: %#v", payload)
		}
		if col.insertDoc != nil {
			t.Fatalf("expected no insert after count error, got %#v", col.insertDoc)
		}
	})

	t.Run("below limit creates", func(t *testing.T) {
		col := &fakeMongoCollection{
			countResult:  2,
			insertedID:   primitive.NewObjectID(),
			singleResult: &fakeMongoSingleResult{err: mongo.ErrNoDocuments},
		}
		withFakeMongo(t, col)
		req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(`{"name":"Profile"}`))
		req.Header.Set("Content-Type", "application/json")
		ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
		ctx.Set("userId", "user-1")

		CreateIdentity(ctx)

		if rec.Code != http.StatusCreated {
			t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if col.insertDoc == nil {
			t.Fatal("expected insert below quota")
		}
	})
}

type concurrentIdentityCollection struct {
	mu           sync.Mutex
	insertedDocs int
}

func (c *concurrentIdentityCollection) Aggregate(_ context.Context, _ interface{}) (MongoCursorIface, error) {
	return &fakeMongoCursor{}, nil
}

func (c *concurrentIdentityCollection) InsertOne(_ context.Context, _ interface{}) (*mongo.InsertOneResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.insertedDocs++
	return &mongo.InsertOneResult{InsertedID: primitive.NewObjectID()}, nil
}

func (c *concurrentIdentityCollection) FindOne(_ context.Context, _ interface{}) MongoSingleResultIface {
	return &fakeMongoSingleResult{err: mongo.ErrNoDocuments}
}

func (c *concurrentIdentityCollection) UpdateOne(_ context.Context, _ interface{}, _ interface{}) (*mongo.UpdateResult, error) {
	return &mongo.UpdateResult{}, nil
}

func (c *concurrentIdentityCollection) DeleteOne(_ context.Context, _ interface{}) (*mongo.DeleteResult, error) {
	return &mongo.DeleteResult{}, nil
}

func (c *concurrentIdentityCollection) CountDocuments(_ context.Context, _ interface{}) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int64(c.insertedDocs), nil
}

func TestCreateIdentity_ConcurrentRequestsRespectQuota(t *testing.T) {
	t.Setenv("MAX_IDENTITIES_PER_USER", "2")
	col := &concurrentIdentityCollection{}
	withFakeMongo(t, col)

	const requests = 16
	var wg sync.WaitGroup
	statuses := make(chan int, requests)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, "/api/identities", bytes.NewBufferString(`{"name":"Profile"}`))
			req.Header.Set("Content-Type", "application/json")
			ctx, rec := apitesting.CreateGinTestContext(http.MethodPost, "/api/identities", req)
			ctx.Set("userId", "user-race")
			CreateIdentity(ctx)
			statuses <- rec.Code
		}()
	}
	wg.Wait()
	close(statuses)

	created := 0
	conflicts := 0
	for status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected status %d", status)
		}
	}
	if created != 2 || conflicts != requests-2 {
		t.Fatalf("expected 2 created and %d conflicts, got %d created and %d conflicts", requests-2, created, conflicts)
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	if col.insertedDocs != 2 {
		t.Fatalf("expected exactly 2 inserted identities, got %d", col.insertedDocs)
	}
}

func TestUpdateIdentityName_RejectsInvalid(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "empty", body: `{"name":""}`, wantErr: "Identity name is required"},
		{name: "whitespace", body: `{"name":"   "}`, wantErr: "Identity name is required"},
		{name: "too long", body: `{"name":"` + strings.Repeat("a", maxIdentityNameLen+1) + `"}`, wantErr: "Identity name must be at most 100 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := primitive.NewObjectID().Hex()
			col := &fakeMongoCollection{}
			withFakeMongo(t, col)
			req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/name", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/name", req)
			ctx.Params = gin.Params{{Key: "id", Value: id}}

			UpdateIdentityName(ctx)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
			}
			payload := decodeResponseMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantErr {
				t.Fatalf("expected error %q, got %#v", tc.wantErr, payload["error"])
			}
			if len(col.updateCalls) != 0 {
				t.Fatalf("expected no update for invalid name, got %#v", col.updateCalls)
			}
		})
	}
}

func TestUpdateIdentityName_TrimsBeforeStoring(t *testing.T) {
	id := primitive.NewObjectID().Hex()
	col := &fakeMongoCollection{updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1}}
	withFakeMongo(t, col)
	req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/name", bytes.NewBufferString(`{"name":"  Fab  "}`))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/name", req)
	ctx.Params = gin.Params{{Key: "id", Value: id}}

	UpdateIdentityName(ctx)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	setDoc := col.updateDoc.(bson.M)["$set"].(bson.M)
	if setDoc["name"] != "Fab" {
		t.Fatalf("expected trimmed name, got %#v", setDoc["name"])
	}
}

func TestUpdateIdentityDescription_RejectsTooLong(t *testing.T) {
	id := primitive.NewObjectID().Hex()
	col := &fakeMongoCollection{}
	withFakeMongo(t, col)
	body := `{"description":"` + strings.Repeat("d", maxIdentityDescriptionLen+1) + `"}`
	req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/description", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/description", req)
	ctx.Params = gin.Params{{Key: "id", Value: id}}

	UpdateIdentityDescription(ctx)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
	}
	payload := decodeResponseMap(t, rec.Body.Bytes())
	if payload["error"] != "Identity description must be at most 4000 characters" {
		t.Fatalf("unexpected error: %#v", payload)
	}
	if len(col.updateCalls) != 0 {
		t.Fatalf("expected no update for invalid description, got %#v", col.updateCalls)
	}
}

func TestUpdateIdentityRoles_RejectsInvalid(t *testing.T) {
	tooMany := make([]string, maxIdentityRoles+1)
	for i := range tooMany {
		tooMany[i] = "backend"
	}
	tooManyJSON := `[`
	for i, role := range tooMany {
		if i > 0 {
			tooManyJSON += ","
		}
		tooManyJSON += `"` + role + `"`
	}
	tooManyJSON += `]`

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{name: "too many", body: `{"roles":` + tooManyJSON + `}`, wantErr: "Maximum of 15 roles allowed"},
		{name: "too short", body: `{"roles":["a"]}`, wantErr: "Each role must be between 2 and 80 characters"},
		{name: "too long", body: `{"roles":["` + strings.Repeat("r", maxIdentityRoleLen+1) + `"]}`, wantErr: "Each role must be between 2 and 80 characters"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := primitive.NewObjectID().Hex()
			col := &fakeMongoCollection{}
			withFakeMongo(t, col)
			req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/roles", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/roles", req)
			ctx.Params = gin.Params{{Key: "id", Value: id}}

			UpdateIdentityRoles(ctx)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
			}
			payload := decodeResponseMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantErr {
				t.Fatalf("expected error %q, got %#v", tc.wantErr, payload["error"])
			}
			if len(col.updateCalls) != 0 {
				t.Fatalf("expected no update for invalid roles, got %#v", col.updateCalls)
			}
		})
	}
}

func TestUpdateIdentityRoles_TrimsAndDeduplicates(t *testing.T) {
	id := primitive.NewObjectID().Hex()
	col := &fakeMongoCollection{updateResult: &mongo.UpdateResult{MatchedCount: 1, ModifiedCount: 1}}
	withFakeMongo(t, col)
	req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/roles", bytes.NewBufferString(`{"roles":[" backend ","Backend"," platform "]} `))
	req.Header.Set("Content-Type", "application/json")
	ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/roles", req)
	ctx.Params = gin.Params{{Key: "id", Value: id}}

	UpdateIdentityRoles(ctx)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	setDoc := col.updateDoc.(bson.M)["$set"].(bson.M)
	roles, ok := setDoc["roles"].([]string)
	if !ok {
		t.Fatalf("roles type mismatch: %T", setDoc["roles"])
	}
	if len(roles) != 2 || roles[0] != "backend" || roles[1] != "platform" {
		t.Fatalf("unexpected normalized roles: %#v", roles)
	}
}

func TestResolveMaxPreferencesPerIdentity(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{name: "default", raw: "", want: defaultMaxPreferencesPerIdentity},
		{name: "configured", raw: "7", want: 7},
		{name: "invalid", raw: "abc", want: defaultMaxPreferencesPerIdentity},
		{name: "zero", raw: "0", want: defaultMaxPreferencesPerIdentity},
		{name: "negative", raw: "-1", want: defaultMaxPreferencesPerIdentity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MAX_PREFERENCES_PER_IDENTITY", tc.raw)
			if got := resolveMaxPreferencesPerIdentity(); got != tc.want {
				t.Fatalf("expected %d, got %d", tc.want, got)
			}
		})
	}
}

func TestUpdateIdentityPreferences_RejectsInvalidFields(t *testing.T) {
	tooMany := make([]string, defaultMaxPreferencesPerIdentity+1)
	for i := range tooMany {
		tooMany[i] = `{"key":"pref_` + string(rune('a'+i/26)) + string(rune('a'+i%26)) + `","guidance":"ok","weight":1,"enabled":true}`
	}
	tooManyJSON := "[" + strings.Join(tooMany, ",") + "]"
	longKey := strings.Repeat("k", maxPreferenceKeyLen+1)
	longGuidance := strings.Repeat("g", maxPreferenceGuidanceLen+1)

	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "too many preferences",
			body:    `{"preferences":` + tooManyJSON + `}`,
			wantErr: "Maximum of 20 preferences allowed",
		},
		{
			name:    "blank key",
			body:    `{"preferences":[{"key":"   ","guidance":"ok","weight":1,"enabled":true}]}`,
			wantErr: "Preference key is required",
		},
		{
			name:    "long key",
			body:    `{"preferences":[{"key":"` + longKey + `","guidance":"ok","weight":1,"enabled":true}]}`,
			wantErr: "Preference key must be at most 64 characters",
		},
		{
			name:    "invalid key chars",
			body:    `{"preferences":[{"key":"bad key!","guidance":"ok","weight":1,"enabled":true}]}`,
			wantErr: "Preference key contains invalid characters",
		},
		{
			name:    "duplicate after trim",
			body:    `{"preferences":[{"key":" remote ","guidance":"a","weight":1,"enabled":true},{"key":"remote","guidance":"b","weight":2,"enabled":true}]}`,
			wantErr: "Duplicate preference key",
		},
		{
			name:    "long guidance",
			body:    `{"preferences":[{"key":"remote","guidance":"` + longGuidance + `","weight":1,"enabled":true}]}`,
			wantErr: "Preference guidance must be at most 500 characters",
		},
		{
			name:    "negative weight",
			body:    `{"preferences":[{"key":"remote","guidance":"ok","weight":-0.1,"enabled":true}]}`,
			wantErr: "Preference weight must be between 0 and 10",
		},
		{
			name:    "oversized weight",
			body:    `{"preferences":[{"key":"remote","guidance":"ok","weight":10.1,"enabled":true}]}`,
			wantErr: "Preference weight must be between 0 and 10",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := primitive.NewObjectID().Hex()
			identCol := &fakeMongoCollection{}
			withFakeMongoMultiCollection(t, map[string]MongoCollectionIface{"identities": identCol})
			req, _ := http.NewRequest(http.MethodPut, "/api/identities/"+id+"/preferences", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			ctx, rec := apitesting.CreateGinTestContext(http.MethodPut, "/api/identities/"+id+"/preferences", req)
			ctx.Params = gin.Params{{Key: "id", Value: id}}

			UpdateIdentityPreferences(ctx)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected status 400, got %d: %s", rec.Code, rec.Body.String())
			}
			payload := decodeResponseMap(t, rec.Body.Bytes())
			if payload["error"] != tc.wantErr {
				t.Fatalf("expected error %q, got %#v", tc.wantErr, payload["error"])
			}
			if len(identCol.updateCalls) != 0 {
				t.Fatalf("expected no identity update for invalid payload, got %#v", identCol.updateCalls)
			}
		})
	}
}

func TestNormalizeIdentityPreferences_RejectsNonFiniteWeights(t *testing.T) {
	for _, weight := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		t.Run("non-finite", func(t *testing.T) {
			_, err := normalizeIdentityPreferences([]identityPreference{
				{Key: "remote", Guidance: "ok", Weight: weight, Enabled: true},
			})
			if err == nil {
				t.Fatal("expected non-finite weight to be rejected")
			}
		})
	}
}

func TestNormalizeIdentityPreferences_TrimsKeyAndAcceptsBounds(t *testing.T) {
	normalized, err := normalizeIdentityPreferences([]identityPreference{
		{Key: "  remote_work  ", Guidance: "ok", Weight: 0, Enabled: true},
		{Key: "tech-stack.v2", Guidance: strings.Repeat("g", maxPreferenceGuidanceLen), Weight: 10, Enabled: false},
	})
	if err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if len(normalized) != 2 || normalized[0].Key != "remote_work" || normalized[1].Key != "tech-stack.v2" {
		t.Fatalf("unexpected normalized preferences: %#v", normalized)
	}
}
