// Package jobfilter contains the canonical Job Discovery matching, scoring,
// and sorting rules shared by the API and the alert evaluator.
package jobfilter

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const (
	maxFilterSearchChars = 200
	maxFilterScore       = 5.0

	defaultMaxPreferencesPerIdentity = 20
)

func resolveMaxPreferencesPerIdentity() int {
	raw := strings.TrimSpace(os.Getenv("MAX_PREFERENCES_PER_IDENTITY"))
	if raw == "" {
		return defaultMaxPreferencesPerIdentity
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultMaxPreferencesPerIdentity
	}
	return value
}

// Filter is the canonical alert/discovery filter.
type Filter struct {
	IdentityID        string
	CompanyID         string
	Search            string
	ScoreThreshold    float64
	MinPreferencesMet int
	RemoteOnly        bool
	HideClosed        bool
}

// FromProto converts the protobuf filter into the shared representation.
func FromProto(protoFilter *common.JobAlertFilter) Filter {
	if protoFilter == nil {
		return Filter{}
	}
	return Filter{
		IdentityID:        strings.TrimSpace(protoFilter.GetIdentityId()),
		CompanyID:         strings.TrimSpace(protoFilter.GetCompanyId()),
		Search:            strings.TrimSpace(protoFilter.GetSearch()),
		ScoreThreshold:    protoFilter.GetScoreThreshold(),
		MinPreferencesMet: int(protoFilter.GetMinPreferencesMet()),
		RemoteOnly:        protoFilter.GetRemoteOnly(),
		HideClosed:        protoFilter.GetHideClosed(),
	}
}

// ToProto converts the shared filter back to its protobuf representation.
func (f Filter) ToProto() *common.JobAlertFilter {
	return &common.JobAlertFilter{
		IdentityId:        f.IdentityID,
		CompanyId:         f.CompanyID,
		Search:            f.Search,
		ScoreThreshold:    f.ScoreThreshold,
		MinPreferencesMet: int32(f.MinPreferencesMet),
		RemoteOnly:        f.RemoteOnly,
		HideClosed:        f.HideClosed,
	}
}

// Equal reports whether two normalized filters are identical.
func (f Filter) Equal(other Filter) bool {
	return f == other
}

// Validate applies the same constraints as GET /api/job-descriptions.
func (f Filter) Validate() error {
	if f.IdentityID != "" {
		if _, err := primitive.ObjectIDFromHex(f.IdentityID); err != nil {
			return errors.New("Invalid identity_id")
		}
	}
	if f.CompanyID != "" {
		if _, err := primitive.ObjectIDFromHex(f.CompanyID); err != nil {
			return errors.New("Invalid company_id")
		}
	}
	if utf8.RuneCountInString(strings.TrimSpace(f.Search)) > maxFilterSearchChars {
		return fmt.Errorf("search must be at most %d characters", maxFilterSearchChars)
	}
	if math.IsNaN(f.ScoreThreshold) || math.IsInf(f.ScoreThreshold, 0) || f.ScoreThreshold < 0 || f.ScoreThreshold > maxFilterScore {
		return fmt.Errorf("score_threshold must be between 0 and %.0f", maxFilterScore)
	}
	if f.MinPreferencesMet < 0 {
		return errors.New("Invalid min_preferences_met")
	}
	maxPreferences := resolveMaxPreferencesPerIdentity()
	if f.MinPreferencesMet > maxPreferences {
		return fmt.Errorf("min_preferences_met must be at most %d", maxPreferences)
	}
	return nil
}

// NormalizeObjectIDValue converts Mongo ObjectIDs and strings to their hex form.
func NormalizeObjectIDValue(value interface{}) (string, bool) {
	switch v := value.(type) {
	case primitive.ObjectID:
		return v.Hex(), true
	case string:
		return v, true
	default:
		return "", false
	}
}

// NormalizeCompanyInfoMap normalizes an embedded company document.
func NormalizeCompanyInfoMap(raw interface{}) (bson.M, bool) {
	companyInfo, ok := raw.(bson.M)
	if !ok {
		return nil, false
	}

	if id, ok := NormalizeObjectIDValue(companyInfo["_id"]); ok {
		companyInfo["id"] = id
		delete(companyInfo, "_id")
	}
	delete(companyInfo, "field_id")
	delete(companyInfo, "field")
	delete(companyInfo, "fieldInfo")
	delete(companyInfo, "field_info")
	return companyInfo, true
}

// NormalizeScoreDoc normalizes identifiers and preference arrays in a score.
func NormalizeScoreDoc(score bson.M) {
	if id, ok := NormalizeObjectIDValue(score["_id"]); ok {
		score["id"] = id
		delete(score, "_id")
	}
	if jobID, ok := NormalizeObjectIDValue(score["job_id"]); ok {
		score["job_id"] = jobID
	}
	if identityID, ok := NormalizeObjectIDValue(score["identity_id"]); ok {
		score["identity_id"] = identityID
	}

	var rawPreferenceScores []interface{}
	switch v := score["preference_scores"].(type) {
	case bson.A:
		rawPreferenceScores = v
	case []interface{}:
		rawPreferenceScores = v
	default:
		return
	}

	preferenceScores := make([]bson.M, 0, len(rawPreferenceScores))
	for _, raw := range rawPreferenceScores {
		pref, ok := raw.(bson.M)
		if !ok {
			continue
		}
		preferenceScores = append(preferenceScores, pref)
	}

	score["preference_scores"] = preferenceScores
}

// NormalizeJobDoc normalizes a job document produced by a Mongo lookup.
func NormalizeJobDoc(doc bson.M) bson.M {
	if id, ok := NormalizeObjectIDValue(doc["_id"]); ok {
		doc["id"] = id
		delete(doc, "_id")
	}

	if companyID, ok := NormalizeObjectIDValue(doc["company"]); ok {
		doc["company_id"] = companyID
	}

	if companyInfo, ok := NormalizeCompanyInfoMap(doc["companyInfo"]); ok {
		doc["company_info"] = companyInfo
		delete(doc, "companyInfo")
	}
	if companyInfo, ok := NormalizeCompanyInfoMap(doc["company_info"]); ok {
		doc["company_info"] = companyInfo
	}

	return doc
}

// ScoreWeightedValue returns the available weighted score for a score document.
func ScoreWeightedValue(scoreDoc bson.M) float64 {
	if scoreDoc == nil {
		return 0
	}
	return NumericValue(scoreDoc["weighted_score"])
}

// ScorePreferencesMetCount counts scored preferences that are not marked N/A.
func ScorePreferencesMetCount(scoreDoc bson.M) int {
	if scoreDoc == nil {
		return 0
	}

	var rawPreferences []interface{}
	switch v := scoreDoc["preference_scores"].(type) {
	case bson.A:
		rawPreferences = v
	case []interface{}:
		rawPreferences = v
	case []bson.M:
		rawPreferences = make([]interface{}, len(v))
		for i, item := range v {
			rawPreferences[i] = item
		}
	default:
		return 0
	}

	count := 0
	for _, item := range rawPreferences {
		preference, ok := item.(bson.M)
		if !ok {
			continue
		}
		if rawAvailable, exists := preference["score_available"]; exists {
			if available, ok := rawAvailable.(bool); ok && !available {
				continue
			}
		}
		count++
	}
	return count
}

// BestScoresByJobID reproduces the API's all-identities score selection.
func BestScoresByJobID(scores []bson.M, identityID string) map[string]bson.M {
	scoreByJobID := make(map[string]bson.M)
	for _, scoreDoc := range scores {
		NormalizeScoreDoc(scoreDoc)
		jobID, _ := scoreDoc["job_id"].(string)
		if jobID == "" {
			continue
		}

		if identityID != "" {
			if StringValue(scoreDoc["identity_id"]) != identityID {
				continue
			}
			scoreByJobID[jobID] = scoreDoc
			continue
		}

		existing, hasExisting := scoreByJobID[jobID]
		candidateScore := ScoreWeightedValue(scoreDoc)
		existingScore := ScoreWeightedValue(existing)
		if !hasExisting ||
			candidateScore > existingScore ||
			(candidateScore == existingScore && ScorePreferencesMetCount(scoreDoc) > ScorePreferencesMetCount(existing)) {
			scoreByJobID[jobID] = scoreDoc
		}
	}
	return scoreByJobID
}

// PassesSearch checks title, description, and company name case-insensitively.
func PassesSearch(job bson.M, searchLower string) bool {
	if strings.TrimSpace(searchLower) == "" {
		return true
	}

	title := strings.ToLower(strings.TrimSpace(StringValue(job["title"])))
	description := strings.ToLower(strings.TrimSpace(StringValue(job["description"])))
	company := strings.ToLower(strings.TrimSpace(CompanyName(job)))

	return strings.Contains(title, searchLower) ||
		strings.Contains(description, searchLower) ||
		strings.Contains(company, searchLower)
}

// LocationIsRemote applies the Job Discovery remote-only heuristic.
func LocationIsRemote(location string) bool {
	normalized := strings.ToLower(strings.TrimSpace(location))
	if normalized == "" {
		return false
	}

	return strings.Contains(normalized, "remote") ||
		strings.Contains(normalized, "worldwide") ||
		strings.Contains(normalized, "anywhere")
}

// IsClosed reports whether a job is explicitly marked closed.
func IsClosed(job bson.M) bool {
	if v, ok := job["is_open"].(bool); ok {
		return !v
	}
	return false
}

// MatchesIdentity preserves the API rule that jobs are visible when they have a
// normalized ID; scores are already scoped to the selected identity.
func MatchesIdentity(job bson.M, identityID string) bool {
	if identityID == "" {
		return true
	}
	return StringValue(job["id"]) != ""
}

// Match reports whether a normalized job/score pair passes the filter.
func Match(job bson.M, scoreDoc bson.M, filter Filter) bool {
	if filter.CompanyID != "" && StringValue(job["company_id"]) != filter.CompanyID {
		return false
	}
	if !MatchesIdentity(job, filter.IdentityID) {
		return false
	}
	if filter.RemoteOnly && !LocationIsRemote(StringValue(job["location"])) {
		return false
	}
	if filter.HideClosed && IsClosed(job) {
		return false
	}
	if !PassesSearch(job, strings.ToLower(strings.TrimSpace(filter.Search))) {
		return false
	}
	if ScoreWeightedValue(scoreDoc) < filter.ScoreThreshold {
		return false
	}
	if filter.MinPreferencesMet > 0 && ScorePreferencesMetCount(scoreDoc) < filter.MinPreferencesMet {
		return false
	}
	return true
}

// Less applies the Job Discovery sort order.
func Less(left, right bson.M, scoreByJobID map[string]bson.M, sortBy, sortDir string) bool {
	directionAsc := sortDir == "asc"

	compareNumbers := func(a float64, b float64) bool {
		if directionAsc {
			return a < b
		}
		return a > b
	}

	compareStrings := func(a string, b string) bool {
		aNorm := strings.ToLower(strings.TrimSpace(a))
		bNorm := strings.ToLower(strings.TrimSpace(b))
		if directionAsc {
			return aNorm < bNorm
		}
		return aNorm > bNorm
	}

	leftID := StringValue(left["id"])
	rightID := StringValue(right["id"])
	leftScoreDoc := scoreByJobID[leftID]
	rightScoreDoc := scoreByJobID[rightID]
	leftScore := ScoreWeightedValue(leftScoreDoc)
	rightScore := ScoreWeightedValue(rightScoreDoc)

	compareMetCount := func(leftDoc bson.M, rightDoc bson.M) bool {
		leftMet := ScorePreferencesMetCount(leftDoc)
		rightMet := ScorePreferencesMetCount(rightDoc)
		if leftMet == rightMet {
			return false
		}
		if directionAsc {
			return leftMet < rightMet
		}
		return leftMet > rightMet
	}

	compareScores := func(leftDoc bson.M, rightDoc bson.M) bool {
		leftScoreVal := ScoreWeightedValue(leftDoc)
		rightScoreVal := ScoreWeightedValue(rightDoc)
		if leftScoreVal != rightScoreVal {
			return compareNumbers(leftScoreVal, rightScoreVal)
		}
		return compareMetCount(leftDoc, rightDoc)
	}

	switch sortBy {
	case "created_at":
		leftVal := TimestampSeconds(left["created_at"])
		rightVal := TimestampSeconds(right["created_at"])
		if leftVal == rightVal {
			return compareScores(leftScoreDoc, rightScoreDoc)
		}
		return compareNumbers(float64(leftVal), float64(rightVal))
	case "updated_at":
		leftVal := TimestampSeconds(left["updated_at"])
		rightVal := TimestampSeconds(right["updated_at"])
		if leftVal == rightVal {
			return compareScores(leftScoreDoc, rightScoreDoc)
		}
		return compareNumbers(float64(leftVal), float64(rightVal))
	case "title":
		leftVal := StringValue(left["title"])
		rightVal := StringValue(right["title"])
		if strings.EqualFold(leftVal, rightVal) {
			return compareScores(leftScoreDoc, rightScoreDoc)
		}
		return compareStrings(leftVal, rightVal)
	case "company":
		leftVal := CompanyName(left)
		rightVal := CompanyName(right)
		if strings.EqualFold(leftVal, rightVal) {
			return compareScores(leftScoreDoc, rightScoreDoc)
		}
		return compareStrings(leftVal, rightVal)
	default:
		if leftScore == rightScore {
			leftMet := ScorePreferencesMetCount(leftScoreDoc)
			rightMet := ScorePreferencesMetCount(rightScoreDoc)
			if leftMet != rightMet {
				return compareMetCount(leftScoreDoc, rightScoreDoc)
			}
			leftUpdated := TimestampSeconds(left["updated_at"])
			rightUpdated := TimestampSeconds(right["updated_at"])
			if leftUpdated == rightUpdated {
				return compareStrings(leftID, rightID)
			}
			return compareNumbers(float64(leftUpdated), float64(rightUpdated))
		}
		return compareNumbers(leftScore, rightScore)
	}
}

// Sort applies the canonical sorting rules in place.
func Sort(jobs []bson.M, scoreByJobID map[string]bson.M, sortBy, sortDir string) {
	sort.SliceStable(jobs, func(i, j int) bool {
		return Less(jobs[i], jobs[j], scoreByJobID, sortBy, sortDir)
	})
}

// StringValue extracts a string from an untyped BSON value.
func StringValue(value interface{}) string {
	if str, ok := value.(string); ok {
		return str
	}
	return ""
}

// NumericValue extracts a numeric value from an untyped BSON value.
func NumericValue(value interface{}) float64 {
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

// TimestampSeconds extracts Unix seconds from the timestamp shapes used in Mongo.
func TimestampSeconds(value interface{}) int64 {
	switch v := value.(type) {
	case interface{ GetSeconds() int64 }:
		return v.GetSeconds()
	case bson.M:
		if seconds, ok := v["seconds"]; ok {
			return int64(NumericValue(seconds))
		}
	case map[string]interface{}:
		if seconds, ok := v["seconds"]; ok {
			return int64(NumericValue(seconds))
		}
	}
	return 0
}

// CompanyName returns the embedded company name or fallback string.
func CompanyName(job bson.M) string {
	if companyInfo, ok := job["company_info"].(bson.M); ok {
		if name, ok := companyInfo["name"].(string); ok {
			return name
		}
	}
	if companyName, ok := job["company_name"].(string); ok {
		return companyName
	}
	return ""
}
