package crawls

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
)

func TestAdminJobDiscoverySummaryAggregatesExistingCollections(t *testing.T) {
	setTestGlobals(t)
	companies := &mockMongoCollection{aggregateFn: func(ctx context.Context, pipeline interface{}) (MongoCursorIface, error) {
		return &heuristicMockCursor{docs: []bson.M{{
			"heuristic":     bson.A{bson.M{"count": 293}},
			"never_checked": bson.A{bson.M{"count": 17}},
			"due_retry":     bson.A{bson.M{"count": 5}},
			"ats_companies": bson.A{
				bson.M{"company_id": "c1", "name": "Acme", "ats_provider": "lever", "ats_slug": "acme"},
				bson.M{"company_id": "c4", "name": "Delta", "ats_provider": "ashby", "ats_slug": "delta"},
				bson.M{"company_id": "c3", "name": "Gamma", "ats_provider": "greenhouse", "ats_slug": "gamma"},
				bson.M{"company_id": "c2", "name": "Beta", "ats_provider": "greenhouse", "ats_slug": "beta"},
			},
		}}}, nil
	}}
	jobs := &mockMongoCollection{aggregateFn: func(ctx context.Context, pipeline interface{}) (MongoCursorIface, error) {
		return &heuristicMockCursor{docs: []bson.M{{
			"inventory": bson.A{bson.M{
				"open_jobs":    120,
				"closed_jobs":  4,
				"new_jobs_24h": 7,
				"new_jobs_7d":  25,
			}},
			"open_company_ids": bson.A{
				bson.M{"company_id": "c1"},
				bson.M{"company_id": "c4"},
			},
			"platforms": bson.A{
				bson.M{"platform": "greenhouse", "open_jobs": 70},
				bson.M{"platform": "lever", "open_jobs": 50},
			},
		}}}, nil
	}}
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			companiesCollectionName: companies,
			jobsCollectionName:      jobs,
		}}}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/job-discovery-summary", GetAdminJobDiscoverySummary)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/crawls/job-discovery-summary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var response jobDiscoverySummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if _, err := time.Parse(time.RFC3339, response.GeneratedAt); err != nil {
		t.Fatalf("expected RFC3339 generated_at, got %q: %v", response.GeneratedAt, err)
	}
	if response.LiveInventory.OpenJobs != 120 || response.LiveInventory.ClosedJobs != 4 ||
		response.LiveInventory.NewJobs24h != 7 || response.LiveInventory.NewJobs7d != 25 ||
		response.LiveInventory.CompaniesWithOpenJobs != 2 {
		t.Fatalf("unexpected live inventory: %+v", response.LiveInventory)
	}
	if response.Funnel.TrackedCompanies != 293 || response.Funnel.ATSResolvedCompanies != 4 ||
		response.Funnel.ATSCompaniesWithOpenJobs != 2 || response.Funnel.OpenJobs != 120 {
		t.Fatalf("unexpected funnel: %+v", response.Funnel)
	}
	if response.Operations.NeverCheckedCompanies != 17 || response.Operations.DueRetryCompanies != 5 ||
		response.Operations.ATSCompaniesWithoutOpenJobs != 2 {
		t.Fatalf("unexpected operations: %+v", response.Operations)
	}
	if len(response.Platforms) != 2 || response.Platforms[0].Platform != "greenhouse" || response.Platforms[0].OpenJobs != 70 {
		t.Fatalf("unexpected platforms: %+v", response.Platforms)
	}
	if len(response.ZeroJobATSCompanies) != 2 || response.ZeroJobATSCompanies[0].Name != "Beta" ||
		response.ZeroJobATSCompanies[0].ATSProvider != "greenhouse" || response.ZeroJobATSCompanies[1].Name != "Gamma" {
		t.Fatalf("unexpected zero-job ATS companies: %+v", response.ZeroJobATSCompanies)
	}
}

func TestAdminJobDiscoverySummaryReturnsEmptyArraysWhenNoData(t *testing.T) {
	setTestGlobals(t)
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			companiesCollectionName: &mockMongoCollection{},
			jobsCollectionName:      &mockMongoCollection{},
		}}}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/job-discovery-summary", GetAdminJobDiscoverySummary)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/crawls/job-discovery-summary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}

	var response jobDiscoverySummaryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Platforms == nil || len(response.Platforms) != 0 {
		t.Fatalf("expected empty platforms array, got %+v", response.Platforms)
	}
	if response.ZeroJobATSCompanies == nil || len(response.ZeroJobATSCompanies) != 0 {
		t.Fatalf("expected empty zero_job_ats_companies array, got %+v", response.ZeroJobATSCompanies)
	}
}

func TestAdminJobDiscoverySummaryHandlesAggregationFailure(t *testing.T) {
	setTestGlobals(t)
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			companiesCollectionName: &mockMongoCollection{aggregateFn: func(ctx context.Context, pipeline interface{}) (MongoCursorIface, error) {
				return nil, errors.New("mongo unavailable")
			}},
		}}}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/job-discovery-summary", GetAdminJobDiscoverySummary)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/crawls/job-discovery-summary", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d body=%s", rec.Code, rec.Body.String())
	}
}
