package crawls

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
)

type heuristicMockCursor struct {
	docs     []bson.M
	position int
}

func (m *heuristicMockCursor) Next(ctx context.Context) bool {
	if m.position >= len(m.docs) {
		return false
	}
	m.position++
	return true
}

func (m *heuristicMockCursor) Decode(v interface{}) error {
	raw, err := bson.Marshal(m.docs[m.position-1])
	if err != nil {
		return err
	}
	return bson.Unmarshal(raw, v)
}

func (m *heuristicMockCursor) Close(ctx context.Context) error { return nil }

type heuristicMockCollection struct {
	docs []bson.M
}

func (m *heuristicMockCollection) Aggregate(ctx context.Context, pipeline interface{}) (MongoCursorIface, error) {
	return &heuristicMockCursor{docs: m.docs}, nil
}

func (m *heuristicMockCollection) FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface {
	return &mockMongoSingleResult{}
}

func TestAdminHeuristicCareersSummaryAggregatesAndSorts(t *testing.T) {
	setTestGlobals(t)
	collection := &heuristicMockCollection{docs: []bson.M{{
		"outcomes": bson.A{
			bson.M{"_id": "ats_found", "count": 5},
			bson.M{"_id": "non_ats_careers_found", "count": 95},
			bson.M{"_id": "js_shell", "count": 11},
			bson.M{"_id": "not_found", "count": 182},
		},
		"vendors": bson.A{
			bson.M{"_id": bson.M{"vendor": "bamboohr", "status": "non_ats_careers_found"}, "count": 14},
			bson.M{"_id": bson.M{"vendor": "bamboohr", "status": "not_found"}, "count": 2},
			bson.M{"_id": bson.M{"vendor": "jazzhr", "status": "non_ats_careers_found"}, "count": 3},
			bson.M{"_id": bson.M{"vendor": "jazzhr", "status": "not_found"}, "count": 1},
			bson.M{"_id": bson.M{"vendor": "ashby", "status": "ats_found"}, "count": 2},
		},
		"terminal": bson.A{bson.M{"count": 7}},
	}}}
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			"companies": collection,
		}}}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/heuristic-careers-summary", GetAdminHeuristicCareersSummary)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/crawls/heuristic-careers-summary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var response heuristicCareersSummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.TrackedCompanies != 293 || response.VendorHintedCompanies != 22 {
		t.Fatalf("unexpected totals: %+v", response)
	}
	if response.Outcomes.TerminalFailure != 7 || response.Outcomes.ATSFound != 5 {
		t.Fatalf("unexpected outcomes: %+v", response.Outcomes)
	}
	if len(response.TopMissingVendors) != 2 {
		t.Fatalf("expected 2 missing vendors, got %+v", response.TopMissingVendors)
	}
	if response.TopMissingVendors[0].Vendor != "bamboohr" || response.TopMissingVendors[0].Count != 16 ||
		response.TopMissingVendors[0].CareersPageFound != 14 || response.TopMissingVendors[0].OtherOutcomes != 2 {
		t.Fatalf("unexpected top vendor: %+v", response.TopMissingVendors[0])
	}
	if response.TopMissingVendors[1].Vendor != "jazzhr" || response.TopMissingVendors[1].Count != 4 {
		t.Fatalf("unexpected second vendor: %+v", response.TopMissingVendors[1])
	}
	if len(response.SupportedATS) != 1 || response.SupportedATS[0].Vendor != "ashby" {
		t.Fatalf("unexpected supported ATS list: %+v", response.SupportedATS)
	}
}
