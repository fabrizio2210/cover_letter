package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeRepo struct {
	databases []UserDatabase
	jobs      map[string]bson.M
	scores    map[string][]bson.M
	settings  map[string]userSetting
	alerts    map[string][]*common.JobAlert
	snapshots map[string]*common.JobAlertSnapshot
	saved     []savedEvaluation
	advanced  []advancedAlert
}

type advancedAlert struct {
	db      string
	alertID string
	nextRun time.Time
}

type userSetting struct {
	email    string
	verified bool
}

type savedEvaluation struct {
	db       string
	alertID  string
	snapshot *common.JobAlertSnapshot
	sets     bson.M
}

func snapshotKey(dbName, alertID string) string { return dbName + "|" + alertID }

func (f *fakeRepo) ListUserDatabases(context.Context) ([]UserDatabase, error) {
	return f.databases, nil
}

func (f *fakeRepo) LoadGlobalJobs(context.Context) (map[string]bson.M, error) {
	return f.jobs, nil
}

func (f *fakeRepo) LoadUserScores(_ context.Context, databaseName string) ([]bson.M, error) {
	return f.scores[databaseName], nil
}

func (f *fakeRepo) LoadUserSettings(_ context.Context, databaseName string) (string, bool, error) {
	setting := f.settings[databaseName]
	return setting.email, setting.verified, nil
}

func (f *fakeRepo) ListDueAlerts(_ context.Context, databaseName string, _ time.Time) ([]*common.JobAlert, error) {
	return f.alerts[databaseName], nil
}

func (f *fakeRepo) LoadSnapshot(_ context.Context, databaseName string, alertID string) (*common.JobAlertSnapshot, error) {
	return f.snapshots[snapshotKey(databaseName, alertID)], nil
}

func (f *fakeRepo) SaveEvaluation(_ context.Context, databaseName string, alertID string, snapshot *common.JobAlertSnapshot, sets bson.M) error {
	f.saved = append(f.saved, savedEvaluation{db: databaseName, alertID: alertID, snapshot: snapshot, sets: sets})
	f.snapshots[snapshotKey(databaseName, alertID)] = snapshot
	return nil
}

func (f *fakeRepo) AdvanceNextRun(_ context.Context, databaseName string, alertID string, nextRun time.Time) error {
	f.advanced = append(f.advanced, advancedAlert{db: databaseName, alertID: alertID, nextRun: nextRun})
	return nil
}

type fakeEmailQueue struct {
	envelopes []emailqueue.EmailEnvelope
	err       error
}

func (f *fakeEmailQueue) Enqueue(_ context.Context, envelope emailqueue.EmailEnvelope) error {
	if f.err != nil {
		return f.err
	}
	f.envelopes = append(f.envelopes, envelope)
	return nil
}

type fakeRetirementPublisher struct {
	events []*common.JobRetireEvent
	err    error
}

func (f *fakeRetirementPublisher) Publish(_ context.Context, event *common.JobRetireEvent) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, event)
	return nil
}

func testWorkerConfig() Config {
	return Config{
		EmailQueueName:          "emails_to_send",
		RetirementQueueName:     "enrichment_retiring_jobs_queue",
		AppBaseURL:              "https://jobs.example.com",
		PollInterval:            time.Minute,
		DigestHourUTC:           8,
		WeeklyDayUTC:            1,
		MaxEmailItems:           25,
		MaxTrackedJobs:          500,
		EnqueueRetirementChecks: true,
	}
}

func newTestWorker(repo *fakeRepo, queue *fakeEmailQueue, retirements *fakeRetirementPublisher, now time.Time) *Worker {
	worker := NewWorker(testWorkerConfig(), repo, queue, retirements, slog.New(slog.NewTextHandler(&discardWriter{}, nil)))
	worker.now = func() time.Time { return now }
	return worker
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestRunOnceSendsDigestAndUpdatesStateOnlyAfterEnqueue(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{
		Id:        "alert-1",
		Name:      "Go jobs",
		Filter:    &common.JobAlertFilter{},
		Cadence:   "daily",
		Enabled:   true,
		NextRunAt: timestamppb.New(now.Add(-time.Hour)),
	}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs: map[string]bson.M{
			"job-a": alertJob("job-a", "Existing", true, 0),
			"job-b": alertJob("job-b", "Brand New", true, 0),
		},
		scores: map[string][]bson.M{ // scores are matched by user below.
			"cover_letter_a": {scoreFor("job-a", 3), scoreFor("job-b", 4)},
		},
		settings: map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:   map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {
				AlertId:     "alert-1",
				TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", Title: "Existing", IsOpen: true, WeightedScore: 3}},
			},
		},
	}
	queue := &fakeEmailQueue{}
	retirements := &fakeRetirementPublisher{}
	worker := newTestWorker(repo, queue, retirements, now)

	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queue.envelopes) != 1 {
		t.Fatalf("expected one email, got %d", len(queue.envelopes))
	}
	envelope := queue.envelopes[0]
	if envelope.Type != "job_notification" || envelope.To != "owner@example.com" || envelope.Subject == "" || envelope.HTML == "" || envelope.Text == "" {
		t.Fatalf("unexpected envelope: %+v", envelope)
	}
	if len(repo.saved) != 1 {
		t.Fatalf("expected one saved evaluation, got %d", len(repo.saved))
	}
	saved := repo.saved[0]
	if len(saved.snapshot.GetTrackedJobs()) != 2 {
		t.Fatalf("expected snapshot with both jobs, got %+v", saved.snapshot.GetTrackedJobs())
	}
	wantNext := time.Date(2026, 1, 6, 8, 0, 0, 0, time.UTC)
	if got := saved.sets["next_run_at"].(*timestamppb.Timestamp).AsTime(); !got.Equal(wantNext) {
		t.Fatalf("next_run_at=%v want %v", got, wantNext)
	}
	if saved.sets["last_notified_at"] == nil || saved.sets["last_checked_at"] == nil {
		t.Fatalf("expected notification and checked timestamps, got %+v", saved.sets)
	}
	if len(retirements.events) != 2 {
		t.Fatalf("expected deduplicated retirement checks for both open jobs, got %d", len(retirements.events))
	}
}

func TestRunOnceQueueFailureDoesNotAdvanceState(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{Id: "alert-1", Name: "Go", Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs:      map[string]bson.M{"job-b": alertJob("job-b", "New", true, 0)},
		scores:    map[string][]bson.M{"cover_letter_a": {scoreFor("job-b", 4)}},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{},
	}
	queue := &fakeEmailQueue{err: errors.New("redis down")}
	worker := newTestWorker(repo, queue, &fakeRetirementPublisher{}, now)

	if err := worker.RunOnce(context.Background()); err == nil {
		t.Fatal("expected RunOnce error on queue failure")
	}
	if len(repo.saved) != 0 {
		t.Fatalf("state must not be saved when enqueue fails: %+v", repo.saved)
	}
}

func TestRunOnceNoChangesUpdatesSnapshotWithoutEmail(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{Id: "alert-1", Name: "Go", Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs:      map[string]bson.M{"job-a": alertJob("job-a", "Existing", true, 0)},
		scores:    map[string][]bson.M{"cover_letter_a": {scoreFor("job-a", 3)}},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {
				AlertId:     "alert-1",
				TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", Title: "Existing", IsOpen: true, WeightedScore: 3}},
			},
		},
	}
	queue := &fakeEmailQueue{}
	worker := newTestWorker(repo, queue, &fakeRetirementPublisher{}, now)

	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queue.envelopes) != 0 {
		t.Fatalf("expected no email for unchanged alert, got %d", len(queue.envelopes))
	}
	if len(repo.saved) != 1 {
		t.Fatalf("expected state update, got %d", len(repo.saved))
	}
	if repo.saved[0].sets["last_notified_at"] != nil {
		t.Fatalf("last_notified_at must not be set without email: %+v", repo.saved[0].sets)
	}
	if repo.saved[0].sets["last_checked_at"] == nil || repo.saved[0].sets["next_run_at"] == nil {
		t.Fatalf("expected checked/next timestamps: %+v", repo.saved[0].sets)
	}
}

func TestRunOnceSkipsUnverifiedUserButKeepsSnapshot(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{Id: "alert-1", Name: "Go", Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs:      map[string]bson.M{"job-a": alertJob("job-a", "Existing", true, 0)},
		scores:    map[string][]bson.M{"cover_letter_a": {scoreFor("job-a", 3)}},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: false}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {
				AlertId:     "alert-1",
				TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", Title: "Existing", IsOpen: true}},
			},
		},
	}
	queue := &fakeEmailQueue{}
	retirements := &fakeRetirementPublisher{}
	worker := newTestWorker(repo, queue, retirements, now)

	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queue.envelopes) != 0 || len(repo.saved) != 0 || len(repo.advanced) != 0 {
		t.Fatalf("unverified user must not receive email or state update: emails=%d saved=%d advanced=%d", len(queue.envelopes), len(repo.saved), len(repo.advanced))
	}
	if len(retirements.events) != 0 {
		t.Fatalf("unverified alert must not enqueue retirement checks, got %+v", retirements.events)
	}
}

func TestRunOnceAdvancesInvalidStoredFilterWithoutSnapshotChange(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{
		Id:      "alert-1",
		Name:    "Go",
		Filter:  &common.JobAlertFilter{MinPreferencesMet: 21},
		Cadence: "daily",
		Enabled: true,
	}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {
				AlertId:     "alert-1",
				TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", IsOpen: true}},
			},
		},
	}
	queue := &fakeEmailQueue{}
	retirements := &fakeRetirementPublisher{}
	worker := newTestWorker(repo, queue, retirements, now)
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.saved) != 0 || len(queue.envelopes) != 0 || len(retirements.events) != 0 {
		t.Fatalf("invalid stored filter must not evaluate/deliver: saved=%d emails=%d retirements=%d", len(repo.saved), len(queue.envelopes), len(retirements.events))
	}
	if len(repo.advanced) != 1 || repo.advanced[0].alertID != "alert-1" {
		t.Fatalf("expected next_run_at advance, got %+v", repo.advanced)
	}
	wantNext := time.Date(2026, 1, 6, 8, 0, 0, 0, time.UTC)
	if !repo.advanced[0].nextRun.Equal(wantNext) {
		t.Fatalf("next_run_at=%v want %v", repo.advanced[0].nextRun, wantNext)
	}
}

func TestRunOnceDeduplicatesRetirementChecksAcrossAlerts(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alertOne := &common.JobAlert{Id: "alert-1", Name: "One", Filter: &common.JobAlertFilter{IdentityId: "507f1f77bcf86cd799439011"}, Cadence: "daily", Enabled: true}
	alertTwo := &common.JobAlert{Id: "alert-2", Name: "Two", Filter: &common.JobAlertFilter{IdentityId: "507f1f77bcf86cd799439011"}, Cadence: "daily", Enabled: true}
	job := alertJob("job-a", "Existing", true, 0)
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs:      map[string]bson.M{"job-a": job},
		scores:    map[string][]bson.M{"cover_letter_a": {scoreFor("job-a", 3)}},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alertOne, alertTwo}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {AlertId: "alert-1", TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", IsOpen: true, WeightedScore: 3}}},
			snapshotKey("cover_letter_a", "alert-2"): {AlertId: "alert-2", TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "job-a", IsOpen: true, WeightedScore: 3}}},
		},
	}
	retirements := &fakeRetirementPublisher{}
	worker := newTestWorker(repo, &fakeEmailQueue{}, retirements, now)
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(retirements.events) != 1 {
		t.Fatalf("expected one deduplicated retirement event, got %d", len(retirements.events))
	}
	event := retirements.events[0]
	if event.GetJobId() != "job-a" || event.GetUserId() != "a" || event.GetIdentityId() != "507f1f77bcf86cd799439011" {
		t.Fatalf("unexpected event: %+v", event)
	}
}

func TestRunOnceRetiredJobSendsDigest(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	alert := &common.JobAlert{Id: "alert-1", Name: "Go", Filter: &common.JobAlertFilter{}, Cadence: "daily", Enabled: true}
	repo := &fakeRepo{
		databases: []UserDatabase{{Name: "cover_letter_a", UserID: "a"}},
		jobs:      map[string]bson.M{},
		settings:  map[string]userSetting{"cover_letter_a": {email: "owner@example.com", verified: true}},
		alerts:    map[string][]*common.JobAlert{"cover_letter_a": {alert}},
		snapshots: map[string]*common.JobAlertSnapshot{
			snapshotKey("cover_letter_a", "alert-1"): {
				AlertId:     "alert-1",
				TrackedJobs: []*common.JobAlertTrackedJob{{JobId: "deleted", Title: "Gone", IsOpen: true}},
			},
		},
	}
	queue := &fakeEmailQueue{}
	retirements := &fakeRetirementPublisher{}
	worker := newTestWorker(repo, queue, retirements, now)
	if err := worker.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(queue.envelopes) != 1 || queue.envelopes[0].Type != "job_notification" {
		t.Fatalf("expected retirement digest, got %+v", queue.envelopes)
	}
	if len(repo.saved) != 1 || len(repo.saved[0].snapshot.GetTrackedJobs()) != 0 {
		t.Fatalf("expected snapshot to drop deleted job, got %+v", repo.saved)
	}
	if len(retirements.events) != 0 {
		t.Fatalf("retired job should not get a retirement check, got %+v", retirements.events)
	}
}
