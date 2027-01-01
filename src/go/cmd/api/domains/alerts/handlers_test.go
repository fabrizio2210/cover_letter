package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeStore struct {
	alerts       map[string]map[string]*common.JobAlert
	snapshots    map[string]map[string]*common.JobAlertSnapshot
	emailChecked map[string]bool
	deletedByID  []string
	ensureCalls  int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		alerts:       map[string]map[string]*common.JobAlert{},
		snapshots:    map[string]map[string]*common.JobAlertSnapshot{},
		emailChecked: map[string]bool{},
	}
}

func (f *fakeStore) EnsureIndexes(_ context.Context, _ string) error {
	f.ensureCalls++
	return nil
}

func (f *fakeStore) IsEmailVerified(_ context.Context, userID string) (bool, error) {
	return f.emailChecked[userID], nil
}

func (f *fakeStore) ListAlerts(_ context.Context, userID string) ([]*common.JobAlert, error) {
	out := []*common.JobAlert{}
	for _, alert := range f.alerts[userID] {
		out = append(out, alert)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].GetCreatedAt().AsTime().After(out[j].GetCreatedAt().AsTime())
	})
	return out, nil
}

func (f *fakeStore) CountAlerts(_ context.Context, userID string) (int64, error) {
	return int64(len(f.alerts[userID])), nil
}

func (f *fakeStore) GetAlert(_ context.Context, userID string, id string) (*common.JobAlert, error) {
	if f.alerts[userID] == nil {
		return nil, ErrNotFound
	}
	alert, ok := f.alerts[userID][id]
	if !ok {
		return nil, ErrNotFound
	}
	return alert, nil
}

func (f *fakeStore) InsertAlert(_ context.Context, userID string, alert *common.JobAlert, snapshot *common.JobAlertSnapshot) error {
	if f.alerts[userID] == nil {
		f.alerts[userID] = map[string]*common.JobAlert{}
	}
	if f.snapshots[userID] == nil {
		f.snapshots[userID] = map[string]*common.JobAlertSnapshot{}
	}
	f.alerts[userID][alert.GetId()] = alert
	if snapshot != nil {
		f.snapshots[userID][snapshot.GetAlertId()] = snapshot
	}
	return nil
}

func (f *fakeStore) UpdateAlert(ctx context.Context, userID string, id string, sets bson.M, snapshot *common.JobAlertSnapshot) error {
	alert, err := f.GetAlert(ctx, userID, id)
	if err != nil {
		return err
	}
	if v, ok := sets["name"].(string); ok {
		alert.Name = v
	}
	if v, ok := sets["cadence"].(string); ok {
		alert.Cadence = v
	}
	if v, ok := sets["enabled"].(bool); ok {
		alert.Enabled = v
	}
	if v, ok := sets["filter"].(*common.JobAlertFilter); ok {
		alert.Filter = v
	}
	if v, ok := sets["tracked_job_count"].(int32); ok {
		alert.TrackedJobCount = v
	}
	if v, ok := sets["next_run_at"].(*timestamppb.Timestamp); ok {
		alert.NextRunAt = v
	}
	if v, ok := sets["updated_at"].(*timestamppb.Timestamp); ok {
		alert.UpdatedAt = v
	}
	if snapshot != nil {
		f.snapshots[userID][snapshot.GetAlertId()] = snapshot
	}
	return nil
}

func (f *fakeStore) DeleteAlert(_ context.Context, userID string, id string) error {
	if f.alerts[userID] == nil || f.alerts[userID][id] == nil {
		return ErrNotFound
	}
	delete(f.alerts[userID], id)
	delete(f.snapshots[userID], id)
	return nil
}

func (f *fakeStore) DeleteAlertsByIdentity(_ context.Context, userID string, identityID string) error {
	for id, alert := range f.alerts[userID] {
		if alert.GetFilter().GetIdentityId() == identityID {
			f.deletedByID = append(f.deletedByID, id)
			delete(f.alerts[userID], id)
			delete(f.snapshots[userID], id)
		}
	}
	return nil
}

func setupAlertsTest(t *testing.T, store *fakeStore, verified bool, tracked []*common.JobAlertTrackedJob) (time.Time, *int) {
	t.Helper()
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	prevStore := getStore
	prevNow := nowFunc
	prevID := newAlertID
	prevBuild := buildSnapshot
	prevGuard := alertSnapshotGuardFactory
	buildCalls := 0
	getStore = func() Store { return store }
	nowFunc = func() time.Time { return now }
	newAlertID = func() string { return "alert-1" }
	buildSnapshot = func(_ context.Context, _ string, _ jobfilter.Filter) ([]*common.JobAlertTrackedJob, error) {
		buildCalls++
		return tracked, nil
	}
	alertSnapshotGuardFactory = func() alertSnapshotGuard {
		return alertSnapshotGuardFunc(func(context.Context, string, int, int) (alertSnapshotReservation, error) {
			return alertSnapshotReservation{Allowed: true}, nil
		})
	}
	store.emailChecked["user-a"] = verified
	t.Cleanup(func() {
		getStore = prevStore
		nowFunc = prevNow
		newAlertID = prevID
		buildSnapshot = prevBuild
		alertSnapshotGuardFactory = prevGuard
	})
	t.Setenv("ALERT_DIGEST_HOUR_UTC", "8")
	t.Setenv("ALERT_WEEKLY_DAY_UTC", "1")
	return now, &buildCalls
}

type alertSnapshotGuardFunc func(ctx context.Context, userID string, perMinute int, perDay int) (alertSnapshotReservation, error)

func (f alertSnapshotGuardFunc) Reserve(ctx context.Context, userID string, perMinute int, perDay int) (alertSnapshotReservation, error) {
	return f(ctx, userID, perMinute, perDay)
}

type alertSnapshotGuardCall struct {
	userID    string
	perMinute int
	perDay    int
}

func withFakeAlertGuard(t *testing.T, reservation alertSnapshotReservation, reserveErr error) *[]alertSnapshotGuardCall {
	t.Helper()
	prev := alertSnapshotGuardFactory
	calls := &[]alertSnapshotGuardCall{}
	alertSnapshotGuardFactory = func() alertSnapshotGuard {
		return alertSnapshotGuardFunc(func(_ context.Context, userID string, perMinute int, perDay int) (alertSnapshotReservation, error) {
			*calls = append(*calls, alertSnapshotGuardCall{userID: userID, perMinute: perMinute, perDay: perDay})
			if reserveErr != nil {
				return alertSnapshotReservation{}, reserveErr
			}
			return reservation, nil
		})
	}
	t.Cleanup(func() { alertSnapshotGuardFactory = prev })
	return calls
}

func alertTestContext(method, path, body, userID string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	if userID != "" {
		c.Set("userId", userID)
	}
	return c, rec
}

func decodeAlertResponse(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("invalid JSON response: %v body=%s", err, body)
	}
	return out
}

func TestCreateJobAlertRequiresVerifiedEmailAndCap(t *testing.T) {
	store := newFakeStore()
	setupAlertsTest(t, store, false, nil)
	body := `{"name":"Remote Go","cadence":"daily","filter":{"identity_id":"507f1f77bcf86cd799439011","search":"go"}}`
	ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
	CreateJobAlert(ctx)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for unverified email, got %d body=%s", rec.Code, rec.Body.String())
	}

	store.emailChecked["user-a"] = true
	for i := 0; i < maxAlertsPerUser; i++ {
		store.alerts["user-a"] = map[string]*common.JobAlert{}
	}
	store.alerts["user-a"] = map[string]*common.JobAlert{}
	for i := 0; i < maxAlertsPerUser; i++ {
		id := string(rune('a' + i))
		store.alerts["user-a"][id] = &common.JobAlert{Id: id, Name: id, Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	}
	ctx, rec = alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
	CreateJobAlert(ctx)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 at cap, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCreateJobAlertSeedsSnapshotAndComputesNextRun(t *testing.T) {
	store := newFakeStore()
	tracked := []*common.JobAlertTrackedJob{
		{JobId: "job-1", Title: "Go Engineer", CompanyName: "Acme", WeightedScore: 4.2, IsOpen: true},
	}
	now, buildCalls := setupAlertsTest(t, store, true, tracked)
	body := `{"name":"  Remote Go  ","cadence":"daily","filter":{"identity_id":"507f1f77bcf86cd799439011","company_id":"507f1f77bcf86cd799439012","search":"go","score_threshold":3,"min_preferences_met":2,"remote_only":true,"hide_closed":true}}`
	ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
	CreateJobAlert(ctx)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d body=%s", rec.Code, rec.Body.String())
	}
	if *buildCalls != 1 {
		t.Fatalf("expected one snapshot build, got %d", *buildCalls)
	}
	alert := store.alerts["user-a"]["alert-1"]
	if alert == nil {
		t.Fatal("expected alert to be stored")
	}
	if alert.GetName() != "Remote Go" || !alert.GetEnabled() || alert.GetTrackedJobCount() != 1 {
		t.Fatalf("unexpected alert: %+v", alert)
	}
	if alert.GetFilter().GetRemoteOnly() != true || alert.GetFilter().GetScoreThreshold() != 3 {
		t.Fatalf("unexpected filter: %+v", alert.GetFilter())
	}
	wantNext := time.Date(2026, 1, 6, 8, 0, 0, 0, time.UTC)
	if !alert.GetNextRunAt().AsTime().Equal(wantNext) {
		t.Fatalf("next_run_at=%v want %v (now=%v)", alert.GetNextRunAt().AsTime(), wantNext, now)
	}
	snapshot := store.snapshots["user-a"]["alert-1"]
	if snapshot == nil || len(snapshot.GetTrackedJobs()) != 1 || snapshot.GetTrackedJobs()[0].GetJobId() != "job-1" {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	response := decodeAlertResponse(t, rec.Body.Bytes())
	if response["id"] != "alert-1" || response["name"] != "Remote Go" || response["tracked_job_count"] != float64(1) {
		t.Fatalf("unexpected response: %#v", response)
	}
	filter, _ := response["filter"].(map[string]interface{})
	if filter["identity_id"] != "507f1f77bcf86cd799439011" || filter["hide_closed"] != true {
		t.Fatalf("unexpected response filter: %#v", filter)
	}
}

func TestCreateJobAlertValidatesInput(t *testing.T) {
	store := newFakeStore()
	setupAlertsTest(t, store, true, nil)
	cases := []struct {
		name string
		body string
	}{
		{"missing name", `{"name":" ","cadence":"daily","filter":{}}`},
		{"bad cadence", `{"name":"x","cadence":"hourly","filter":{}}`},
		{"missing filter", `{"name":"x","cadence":"daily"}`},
		{"bad identity", `{"name":"x","cadence":"daily","filter":{"identity_id":"bad"}}`},
		{"bad min prefs", `{"name":"x","cadence":"daily","filter":{"min_preferences_met":-1}}`},
		{"too many min prefs", `{"name":"x","cadence":"daily","filter":{"min_preferences_met":21}}`},
		{"bad score threshold high", `{"name":"x","cadence":"daily","filter":{"score_threshold":5.5}}`},
		{"bad score threshold negative", `{"name":"x","cadence":"daily","filter":{"score_threshold":-1}}`},
		{"search too long", `{"name":"x","cadence":"daily","filter":{"search":"` + strings.Repeat("a", 201) + `"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", tc.body, "user-a")
			CreateJobAlert(ctx)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestUpdateJobAlertOnlyResetsSnapshotWhenFilterChanges(t *testing.T) {
	store := newFakeStore()
	now, buildCalls := setupAlertsTest(t, store, true, []*common.JobAlertTrackedJob{{JobId: "new", IsOpen: true}})
	existing := &common.JobAlert{
		Id:              "alert-1",
		Name:            "Original",
		Filter:          &common.JobAlertFilter{IdentityId: "507f1f77bcf86cd799439011", Search: "go"},
		Cadence:         "daily",
		Enabled:         true,
		TrackedJobCount: 1,
		NextRunAt:       timestamppb.New(now.Add(time.Hour)),
		CreatedAt:       timestamppb.New(now.Add(-time.Hour)),
		UpdatedAt:       timestamppb.New(now.Add(-time.Hour)),
	}
	store.alerts["user-a"] = map[string]*common.JobAlert{"alert-1": existing}
	store.snapshots["user-a"] = map[string]*common.JobAlertSnapshot{"alert-1": {AlertId: "alert-1", TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "old", IsOpen: true}}}}
	store.emailChecked["user-a"] = true

	// Name and cadence changes must not reseed; cadence recomputes next run.
	ctx, rec := alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"name":"Renamed","cadence":"weekly"}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if *buildCalls != 0 {
		t.Fatalf("expected no snapshot build for non-filter update, got %d", *buildCalls)
	}
	wantNext := time.Date(2026, 1, 12, 8, 0, 0, 0, time.UTC)
	if !store.alerts["user-a"]["alert-1"].GetNextRunAt().AsTime().Equal(wantNext) {
		t.Fatalf("expected weekly next run %v, got %v", wantNext, store.alerts["user-a"]["alert-1"].GetNextRunAt().AsTime())
	}
	if snap := store.snapshots["user-a"]["alert-1"]; snap.GetTrackedJobs()[0].GetJobId() != "old" {
		t.Fatal("snapshot should be unchanged for name/cadence update")
	}

	// Same normalized filter is not a filter change.
	ctx, rec = alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"filter":{"identity_id":"507f1f77bcf86cd799439011","search":" go "}}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusOK || *buildCalls != 0 {
		t.Fatalf("expected normalized-equal filter to keep snapshot, status=%d builds=%d", rec.Code, *buildCalls)
	}

	// Actual filter change resets snapshot and count.
	ctx, rec = alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"filter":{"identity_id":"507f1f77bcf86cd799439011","search":"rust"}}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if *buildCalls != 1 {
		t.Fatalf("expected one snapshot build, got %d", *buildCalls)
	}
	if snap := store.snapshots["user-a"]["alert-1"]; len(snap.GetTrackedJobs()) != 1 || snap.GetTrackedJobs()[0].GetJobId() != "new" {
		t.Fatalf("expected snapshot reset, got %+v", snap)
	}
	if got := store.alerts["user-a"]["alert-1"].GetTrackedJobCount(); got != 1 {
		t.Fatalf("expected count 1, got %d", got)
	}
}

func TestUpdateJobAlertEnableRequiresVerificationAndRejectsOtherUsers(t *testing.T) {
	store := newFakeStore()
	now, _ := setupAlertsTest(t, store, false, nil)
	existing := &common.JobAlert{
		Id:        "alert-1",
		Name:      "Paused",
		Filter:    &common.JobAlertFilter{},
		Cadence:   "daily",
		Enabled:   false,
		NextRunAt: timestamppb.New(now),
	}
	store.alerts["user-a"] = map[string]*common.JobAlert{"alert-1": existing}
	store.alerts["user-b"] = map[string]*common.JobAlert{"alert-1": existing}

	ctx, rec := alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"enabled":true}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when enabling unverified, got %d", rec.Code)
	}
	if existing.GetEnabled() {
		t.Fatal("alert must remain paused after failed enable")
	}

	store.emailChecked["user-a"] = true
	ctx, rec = alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"enabled":true}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling verified alert, got %d body=%s", rec.Code, rec.Body.String())
	}

	// user-a cannot update an alert belonging only to user-b.
	store.alerts["user-a"] = map[string]*common.JobAlert{}
	ctx, rec = alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"name":"Hijack"}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for other user's alert, got %d", rec.Code)
	}
}

func TestListAndDeleteJobAlerts(t *testing.T) {
	store := newFakeStore()
	now, _ := setupAlertsTest(t, store, true, nil)
	store.alerts["user-a"] = map[string]*common.JobAlert{
		"older": {
			Id: "older", Name: "Older", Filter: &common.JobAlertFilter{Search: "go"}, Cadence: "daily", Enabled: true,
			CreatedAt: timestamppb.New(now.Add(-time.Hour)),
		},
		"newer": {
			Id: "newer", Name: "Newer", Filter: &common.JobAlertFilter{Search: "rust"}, Cadence: "weekly", Enabled: false,
			CreatedAt: timestamppb.New(now),
		},
	}
	store.snapshots["user-a"] = map[string]*common.JobAlertSnapshot{
		"older": {AlertId: "older", TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "j1"}}},
	}

	ctx, rec := alertTestContext(http.MethodGet, "/api/job-alerts", "", "user-a")
	ListJobAlerts(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var list []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0]["id"] != "newer" || list[1]["id"] != "older" {
		t.Fatalf("expected created_at desc order, got %#v", list)
	}
	if _, hasSnapshot := list[1]["tracked_jobs"]; hasSnapshot {
		t.Fatal("list response must not include snapshot payload")
	}

	ctx, rec = alertTestContext(http.MethodDelete, "/api/job-alerts/older", "", "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "older"}}
	DeleteJobAlert(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if store.alerts["user-a"]["older"] != nil || store.snapshots["user-a"]["older"] != nil {
		t.Fatal("expected alert and snapshot to be deleted")
	}
	ctx, rec = alertTestContext(http.MethodDelete, "/api/job-alerts/older", "", "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "older"}}
	DeleteJobAlert(ctx)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second delete, got %d", rec.Code)
	}
}

func TestRemoveAlertsForIdentityDeletesScopedAlerts(t *testing.T) {
	store := newFakeStore()
	setupAlertsTest(t, store, true, nil)
	const identityA = "507f1f77bcf86cd799439011"
	const identityB = "507f1f77bcf86cd799439012"
	store.alerts["user-a"] = map[string]*common.JobAlert{
		"a": {Id: "a", Filter: &common.JobAlertFilter{IdentityId: identityA}},
		"b": {Id: "b", Filter: &common.JobAlertFilter{IdentityId: identityB}},
	}
	store.snapshots["user-a"] = map[string]*common.JobAlertSnapshot{
		"a": {AlertId: "a"},
		"b": {AlertId: "b"},
	}
	if err := RemoveAlertsForIdentity(context.Background(), "user-a", identityA); err != nil {
		t.Fatal(err)
	}
	if store.alerts["user-a"]["a"] != nil || store.snapshots["user-a"]["a"] != nil {
		t.Fatal("expected scoped alert and snapshot deleted")
	}
	if store.alerts["user-a"]["b"] == nil || store.snapshots["user-a"]["b"] == nil {
		t.Fatal("expected unrelated alert to remain")
	}
}

func TestJobAlertsRequireAuthentication(t *testing.T) {
	ctx, rec := alertTestContext(http.MethodGet, "/api/job-alerts", "", "")
	ListJobAlerts(ctx)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Authentication required") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestUpdateJobAlertReturnsStoreErrors(t *testing.T) {
	store := &errorStore{fakeStore: newFakeStore(), updateErr: errors.New("boom")}
	now, _ := setupAlertsTest(t, store.fakeStore, true, nil)
	store.alerts["user-a"] = map[string]*common.JobAlert{"alert-1": {Id: "alert-1", Name: "x", Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true, NextRunAt: timestamppb.New(now)}}
	prevStore := getStore
	getStore = func() Store { return store }
	t.Cleanup(func() { getStore = prevStore })
	ctx, rec := alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"name":"y"}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
}

type errorStore struct {
	*fakeStore
	updateErr error
}

func (e *errorStore) UpdateAlert(_ context.Context, _ string, _ string, _ bson.M, _ *common.JobAlertSnapshot) error {
	return e.updateErr
}

func TestCreateJobAlertRateLimited(t *testing.T) {
	store := newFakeStore()
	_, buildCalls := setupAlertsTest(t, store, true, []*common.JobAlertTrackedJob{{JobId: "job-1"}})
	calls := withFakeAlertGuard(t, alertSnapshotReservation{Allowed: false, RetryAfter: 42 * time.Second}, nil)
	body := `{"name":"Remote Go","cadence":"daily","filter":{"search":"go"}}`
	ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
	CreateJobAlert(ctx)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "42" {
		t.Fatalf("expected Retry-After=42, got %q", rec.Header().Get("Retry-After"))
	}
	payload := decodeAlertResponse(t, rec.Body.Bytes())
	if payload["error"] != "Job alert updates are temporarily rate limited" || payload["retry_after_seconds"] != float64(42) {
		t.Fatalf("unexpected response: %#v", payload)
	}
	if *buildCalls != 0 {
		t.Fatalf("rate-limited create must not build snapshot, got %d calls", *buildCalls)
	}
	if len(store.alerts["user-a"]) != 0 {
		t.Fatalf("rate-limited create must not persist alert: %+v", store.alerts["user-a"])
	}
	if len(*calls) != 1 || (*calls)[0].userID != "user-a" {
		t.Fatalf("unexpected guard calls: %#v", *calls)
	}
}

func TestCreateJobAlertRateLimitFailsOpen(t *testing.T) {
	store := newFakeStore()
	_, buildCalls := setupAlertsTest(t, store, true, []*common.JobAlertTrackedJob{{JobId: "job-1"}})
	withFakeAlertGuard(t, alertSnapshotReservation{}, errors.New("redis down"))
	body := `{"name":"Remote Go","cadence":"daily","filter":{"search":"go"}}`
	ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
	CreateJobAlert(ctx)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 when Redis fails open, got %d body=%s", rec.Code, rec.Body.String())
	}
	if *buildCalls != 1 {
		t.Fatalf("expected snapshot build, got %d", *buildCalls)
	}
}

func TestUpdateJobAlertSnapshotRateLimited(t *testing.T) {
	store := newFakeStore()
	now, buildCalls := setupAlertsTest(t, store, true, []*common.JobAlertTrackedJob{{JobId: "new"}})
	existing := &common.JobAlert{
		Id:        "alert-1",
		Name:      "Original",
		Filter:    &common.JobAlertFilter{Search: "go"},
		Cadence:   "daily",
		Enabled:   true,
		NextRunAt: timestamppb.New(now),
	}
	store.alerts["user-a"] = map[string]*common.JobAlert{"alert-1": existing}
	withFakeAlertGuard(t, alertSnapshotReservation{Allowed: false, RetryAfter: 90 * time.Second}, nil)

	ctx, rec := alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"filter":{"search":"rust"}}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") != "90" {
		t.Fatalf("expected Retry-After=90, got %q", rec.Header().Get("Retry-After"))
	}
	if *buildCalls != 0 {
		t.Fatalf("rate-limited update must not build snapshot, got %d", *buildCalls)
	}
	if existing.GetFilter().GetSearch() != "go" {
		t.Fatalf("rate-limited update mutated filter: %+v", existing.GetFilter())
	}
}

func TestUpdateJobAlertNonFilterUpdateBypassesRateLimit(t *testing.T) {
	store := newFakeStore()
	now, buildCalls := setupAlertsTest(t, store, true, nil)
	existing := &common.JobAlert{
		Id:        "alert-1",
		Name:      "Original",
		Filter:    &common.JobAlertFilter{Search: "go"},
		Cadence:   "daily",
		Enabled:   true,
		NextRunAt: timestamppb.New(now),
	}
	store.alerts["user-a"] = map[string]*common.JobAlert{"alert-1": existing}
	calls := withFakeAlertGuard(t, alertSnapshotReservation{Allowed: false}, nil)

	ctx, rec := alertTestContext(http.MethodPut, "/api/job-alerts/alert-1", `{"name":"Renamed"}`, "user-a")
	ctx.Params = gin.Params{{Key: "id", Value: "alert-1"}}
	UpdateJobAlert(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for non-filter update, got %d body=%s", rec.Code, rec.Body.String())
	}
	if *buildCalls != 0 {
		t.Fatalf("expected no snapshot build, got %d", *buildCalls)
	}
	if len(*calls) != 0 {
		t.Fatalf("non-filter update must bypass rate guard, got %#v", *calls)
	}
}

func TestCreateJobAlertCapIsRaceSafe(t *testing.T) {
	store := newFakeStore()
	now, _ := setupAlertsTest(t, store, true, nil)
	store.alerts["user-a"] = map[string]*common.JobAlert{}
	for i := 0; i < maxAlertsPerUser-1; i++ {
		id := "existing-" + string(rune('a'+i))
		store.alerts["user-a"][id] = &common.JobAlert{Id: id, Name: id, Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	}
	_ = now

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	buildSnapshot = func(_ context.Context, _ string, _ jobfilter.Filter) ([]*common.JobAlertTrackedJob, error) {
		once.Do(func() {
			close(started)
			<-release
		})
		return nil, nil
	}

	body := `{"name":"Remote Go","cadence":"daily","filter":{"search":"go"}}`
	results := make(chan int, 2)
	go func() {
		ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
		CreateJobAlert(ctx)
		results <- rec.Code
	}()
	<-started
	go func() {
		ctx, rec := alertTestContext(http.MethodPost, "/api/job-alerts", body, "user-a")
		CreateJobAlert(ctx)
		results <- rec.Code
	}()
	close(release)

	codes := []int{<-results, <-results}
	created, conflicted := 0, 0
	for _, code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicted++
		default:
			t.Fatalf("unexpected status in concurrent create: %d", code)
		}
	}
	if created != 1 || conflicted != 1 {
		t.Fatalf("expected one create and one conflict, got %v", codes)
	}
	if got := len(store.alerts["user-a"]); got != maxAlertsPerUser {
		t.Fatalf("expected alert count at cap, got %d", got)
	}
}
