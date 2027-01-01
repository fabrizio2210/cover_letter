package main

import (
	"testing"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
)

func alertJob(id, title string, open bool, score float64) bson.M {
	job := bson.M{
		"id":         id,
		"title":      title,
		"company_id": "company-1",
		"location":   "Remote",
		"source_url": "https://example.com/" + id,
	}
	if open {
		job["is_open"] = true
	} else {
		job["is_open"] = false
	}
	_ = score
	return job
}

func scoreFor(id string, value float64) bson.M {
	return bson.M{
		"job_id":         id,
		"identity_id":    "identity-a",
		"weighted_score": value,
		"preference_scores": bson.A{
			bson.M{"score_available": true},
		},
	}
}

func TestEvaluateAlertDetectsNewJobs(t *testing.T) {
	jobs := map[string]bson.M{"a": alertJob("a", "A", true, 0), "b": alertJob("b", "B", true, 0)}
	scores := []bson.M{scoreFor("a", 3), scoreFor("b", 4)}
	previous := []*common.JobAlertTrackedJob{{JobId: "a", Title: "A", IsOpen: true, WeightedScore: 3}}

	result := EvaluateAlert(jobfilter.Filter{}, previous, jobs, scores, 500)
	if len(result.NewJobs) != 1 || result.NewJobs[0].GetJobId() != "b" {
		t.Fatalf("expected only b as new, got %+v", result.NewJobs)
	}
	if len(result.RetiredJobs) != 0 {
		t.Fatalf("unexpected retirements: %+v", result.RetiredJobs)
	}
	if len(result.Current) != 2 {
		t.Fatalf("expected 2 tracked current jobs, got %d", len(result.Current))
	}
}

func TestEvaluateAlertRetiresClosedAndDeletedJobsOnce(t *testing.T) {
	previous := []*common.JobAlertTrackedJob{
		{JobId: "closed", Title: "Closed", IsOpen: true},
		{JobId: "deleted", Title: "Deleted", IsOpen: true},
		{JobId: "already-retired", Title: "Old", IsOpen: false},
	}
	jobs := map[string]bson.M{
		"closed": alertJob("closed", "Closed", false, 0),
		"other":  alertJob("other", "Other", true, 0),
	}
	result := EvaluateAlert(jobfilter.Filter{}, previous, jobs, nil, 500)
	if len(result.RetiredJobs) != 2 {
		t.Fatalf("expected closed and deleted retirements, got %+v", result.RetiredJobs)
	}
	retiredIDs := map[string]bool{}
	for _, job := range result.RetiredJobs {
		retiredIDs[job.GetJobId()] = true
	}
	if !retiredIDs["closed"] || !retiredIDs["deleted"] || retiredIDs["already-retired"] {
		t.Fatalf("unexpected retired jobs: %#v", retiredIDs)
	}

	// hide_closed removes the closed job from the snapshot but still reports it once.
	hidden := EvaluateAlert(jobfilter.Filter{HideClosed: true}, previous, jobs, nil, 500)
	if len(hidden.RetiredJobs) != 2 {
		t.Fatalf("expected retirements with hide_closed too, got %+v", hidden.RetiredJobs)
	}
	seenOther := false
	for _, job := range hidden.Current {
		if job.GetJobId() == "closed" {
			t.Fatal("closed job must not remain in hide_closed snapshot")
		}
		if job.GetJobId() == "other" {
			seenOther = true
		}
	}
	if !seenOther {
		t.Fatal("expected other open job in current snapshot")
	}

	// Evaluating again from the updated snapshot must not report the same retirement twice.
	second := EvaluateAlert(jobfilter.Filter{}, result.Current, map[string]bson.M{"other": jobs["other"]}, nil, 500)
	if len(second.RetiredJobs) != 0 {
		t.Fatalf("retirement reported twice: %+v", second.RetiredJobs)
	}
}

func TestEvaluateAlertDropsFilterFalloutWithoutRetirement(t *testing.T) {
	previous := []*common.JobAlertTrackedJob{{JobId: "a", Title: "Go Engineer", IsOpen: true}}
	jobs := map[string]bson.M{"a": alertJob("a", "Go Engineer", true, 0)}
	result := EvaluateAlert(jobfilter.Filter{Search: "rust"}, previous, jobs, nil, 500)
	if len(result.RetiredJobs) != 0 {
		t.Fatalf("open job that fell out of filter must not be retired: %+v", result.RetiredJobs)
	}
	if len(result.Current) != 0 {
		t.Fatalf("expected filter fallout to leave snapshot: %+v", result.Current)
	}
}

func TestEvaluateAlertOpenJobIsNotNewAfterReopen(t *testing.T) {
	previous := []*common.JobAlertTrackedJob{{JobId: "a", Title: "A", IsOpen: false}}
	jobs := map[string]bson.M{"a": alertJob("a", "A", true, 0)}
	result := EvaluateAlert(jobfilter.Filter{}, previous, jobs, nil, 500)
	if len(result.NewJobs) != 0 {
		t.Fatalf("previously tracked job must not be reported as new: %+v", result.NewJobs)
	}
	if len(result.Current) != 1 || !result.Current[0].GetIsOpen() {
		t.Fatalf("expected reopened job in current snapshot: %+v", result.Current)
	}
}

func TestEvaluateAlertCapsTrackedJobsAndNewJobs(t *testing.T) {
	jobs := map[string]bson.M{
		"a": alertJob("a", "A", true, 0),
		"b": alertJob("b", "B", true, 0),
		"c": alertJob("c", "C", true, 0),
	}
	scores := []bson.M{scoreFor("a", 1), scoreFor("b", 5), scoreFor("c", 3)}
	previous := []*common.JobAlertTrackedJob{{JobId: "a", Title: "A", IsOpen: true, WeightedScore: 1}}

	result := EvaluateAlert(jobfilter.Filter{}, previous, jobs, scores, 2)
	if len(result.Current) != 2 || result.Current[0].GetJobId() != "b" || result.Current[1].GetJobId() != "c" {
		t.Fatalf("expected top two current jobs, got %+v", result.Current)
	}
	if len(result.NewJobs) != 2 {
		t.Fatalf("expected new jobs limited to capped current set, got %+v", result.NewJobs)
	}
	for _, job := range result.NewJobs {
		if job.GetJobId() == "a" {
			t.Fatalf("capped-out job should not be reported as new: %+v", result.NewJobs)
		}
	}
	if len(result.RetiredJobs) != 0 {
		t.Fatalf("capped-out job must not be reported as retired, got %+v", result.RetiredJobs)
	}
}
