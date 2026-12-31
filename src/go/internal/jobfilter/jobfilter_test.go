package jobfilter

import (
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestMatchAppliesAllFilterFields(t *testing.T) {
	job := bson.M{
		"id":          "job-1",
		"company_id":  "company-1",
		"title":       "Senior Go Engineer",
		"description": "Build reliable distributed systems",
		"company_info": bson.M{
			"name": "Acme Remote",
		},
		"location": "Remote - Europe",
		"is_open":  true,
	}
	score := bson.M{
		"weighted_score": 4.2,
		"preference_scores": bson.A{
			bson.M{"score_available": true},
			bson.M{"score_available": true},
			bson.M{"score_available": false},
		},
	}

	base := Filter{ScoreThreshold: 4.0}
	if !Match(job, score, base) {
		t.Fatal("expected base filter to match")
	}

	cases := []struct {
		name   string
		mutate func(*Filter)
	}{
		{"company mismatch", func(f *Filter) { f.CompanyID = "company-2" }},
		{"search mismatch", func(f *Filter) { f.Search = "rust" }},
		{"score mismatch", func(f *Filter) { f.ScoreThreshold = 4.5 }},
		{"preference count", func(f *Filter) { f.MinPreferencesMet = 3 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filter := base
			tc.mutate(&filter)
			if Match(job, score, filter) {
				t.Fatalf("expected filter %+v not to match", filter)
			}
		})
	}

	if !Match(job, score, Filter{CompanyID: "company-1", Search: "acme", RemoteOnly: true, MinPreferencesMet: 2}) {
		t.Fatal("expected matching company/search/remote/preferences")
	}
	nonRemote := bson.M{"id": "job-2", "location": "London", "title": "Engineer"}
	if Match(nonRemote, nil, Filter{RemoteOnly: true}) {
		t.Fatal("expected non-remote job to be rejected")
	}
}

func TestHideClosedAndMissingIsOpen(t *testing.T) {
	job := bson.M{"id": "job-1"}
	if IsClosed(job) {
		t.Fatal("missing is_open must be treated as open")
	}
	if !Match(job, nil, Filter{HideClosed: true}) {
		t.Fatal("open job should pass hide_closed")
	}
	job["is_open"] = false
	if !IsClosed(job) {
		t.Fatal("is_open=false must be closed")
	}
	if Match(job, nil, Filter{HideClosed: true}) {
		t.Fatal("closed job must be rejected by hide_closed")
	}
	if !Match(job, nil, Filter{HideClosed: false}) {
		t.Fatal("closed job must remain matchable when hide_closed is false")
	}
}

func TestBestScoresByJobIDMatchesExistingSelection(t *testing.T) {
	scores := []bson.M{
		{
			"job_id":         "job-1",
			"identity_id":    "identity-a",
			"weighted_score": 3.0,
			"preference_scores": bson.A{
				bson.M{"score_available": true},
			},
		},
		{
			"job_id":         "job-1",
			"identity_id":    "identity-b",
			"weighted_score": 4.5,
			"preference_scores": bson.A{
				bson.M{"score_available": true},
				bson.M{"score_available": true},
			},
		},
	}

	all := BestScoresByJobID(scores, "")
	if got := ScoreWeightedValue(all["job-1"]); got != 4.5 {
		t.Fatalf("expected highest score 4.5, got %v", got)
	}

	scoped := BestScoresByJobID([]bson.M{scores[0]}, "identity-a")
	if got := ScoreWeightedValue(scoped["job-1"]); got != 3.0 {
		t.Fatalf("expected identity-scoped score 3.0, got %v", got)
	}
}

func TestNormalizeJobDocAndValidation(t *testing.T) {
	companyID := primitive.NewObjectID()
	jobID := primitive.NewObjectID()
	doc := bson.M{
		"_id":     jobID,
		"company": companyID,
		"companyInfo": bson.M{
			"_id":  companyID,
			"name": "Example",
		},
	}
	normalized := NormalizeJobDoc(doc)
	if normalized["id"] != jobID.Hex() || normalized["company_id"] != companyID.Hex() {
		t.Fatalf("expected normalized IDs, got %#v", normalized)
	}
	if CompanyName(normalized) != "Example" {
		t.Fatalf("expected company name, got %q", CompanyName(normalized))
	}
	if err := (Filter{IdentityID: "not-an-object-id"}).Validate(); err == nil {
		t.Fatal("expected invalid identity_id error")
	}
	if err := (Filter{CompanyID: "bad"}).Validate(); err == nil {
		t.Fatal("expected invalid company_id error")
	}
	if err := (Filter{MinPreferencesMet: -1}).Validate(); err == nil {
		t.Fatal("expected invalid min_preferences_met error")
	}
}

func TestFilterProtoRoundTripAndEquality(t *testing.T) {
	filter := Filter{
		IdentityID:        "507f1f77bcf86cd799439011",
		CompanyID:         "507f1f77bcf86cd799439012",
		Search:            "engineer",
		ScoreThreshold:    3.5,
		MinPreferencesMet: 2,
		RemoteOnly:        true,
		HideClosed:        true,
	}
	roundTrip := FromProto(filter.ToProto())
	if !filter.Equal(roundTrip) {
		t.Fatalf("round trip changed filter: %#v != %#v", filter, roundTrip)
	}
}

func TestLessSortsByScoreAndPreferences(t *testing.T) {
	left := bson.M{"id": "a", "updated_at": bson.M{"seconds": int64(10)}}
	right := bson.M{"id": "b", "updated_at": bson.M{"seconds": int64(11)}}
	scores := map[string]bson.M{
		"a": {"weighted_score": 3.0},
		"b": {"weighted_score": 4.0},
	}
	if !Less(right, left, scores, "score", "desc") {
		t.Fatal("expected higher-scored job to sort first in descending order")
	}
	if !Less(left, right, scores, "score", "asc") {
		t.Fatal("expected lower-scored job to sort first in ascending order")
	}
}
