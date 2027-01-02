package crawls

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	testctx "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func workflowRunTestDecode(doc bson.M) func(v interface{}) error {
	return func(v interface{}) error {
		raw, err := bson.Marshal(doc)
		if err != nil {
			return err
		}
		return bson.Unmarshal(raw, v)
	}
}

func setStatsDocProvider(doc bson.M) {
	collection := &mockMongoCollection{
		findOneFn: func(ctx context.Context, filter interface{}) MongoSingleResultIface {
			return &mockMongoSingleResult{decodeFn: workflowRunTestDecode(doc)}
		},
	}
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{
			db: &mockMongoDatabase{
				collections: map[string]MongoCollectionIface{
					statsCollectionName: collection,
				},
			},
		}
	})
}

func TestGetLastRunWorkflowStatsPrefersPersistedRuns(t *testing.T) {
	setTestGlobals(t)
	now := time.Now().UTC().Truncate(time.Second)
	crawlHub.publish(&models.CrawlProgress{
		RunId:      "hub-run",
		Status:     "completed",
		WorkflowId: workflowCrawlerLevelsfyi,
		Completed:  99,
		UpdatedAt:  timestamppb.New(now),
	})
	lastRunsDoc := bson.M{
		"_id": lastRunsDocID,
		"last_completed_by_workflow": bson.M{
			workflowCrawlerATSExtraction: bson.M{
				"run_id":               "run-ats",
				"workflow_run_id":      "wf-ats",
				"status":               "completed",
				"completed_at":         now.Add(-time.Minute),
				"duration_ms":          4200,
				"inserted_jobs":        3,
				"updated_jobs":         2,
				"discovered_jobs":      5,
				"inserted_companies":   0,
				"updated_companies":    0,
				"discovered_companies": 0,
			},
			workflowCrawler4DayWeek: bson.M{
				"run_id":               "run-4dw",
				"workflow_run_id":      "wf-4dw",
				"status":               "completed",
				"completed_at":         now,
				"duration_ms":          1000,
				"inserted_jobs":        1,
				"updated_jobs":         1,
				"discovered_jobs":      2,
				"inserted_companies":   2,
				"updated_companies":    3,
				"discovered_companies": 5,
			},
		},
	}
	setStatsDocProvider(lastRunsDoc)

	c, w := testctx.CreateGinTestContext(http.MethodGet, "/api/crawls/last-run/workflow-stats", nil)
	GetLastRunWorkflowStats(c)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var response lastRunWorkflowStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response.Workflows) != 2 {
		t.Fatalf("expected 2 workflows, got %+v", response.Workflows)
	}
	if response.Workflows[0].WorkflowID != workflowCrawler4DayWeek || response.Workflows[1].WorkflowID != workflowCrawlerATSExtraction {
		t.Fatalf("unexpected workflow order: %+v", response.Workflows)
	}
	first := response.Workflows[0]
	if first.InsertedJobs != 1 || first.UpdatedJobs != 1 || first.DiscoveredJobs != 2 ||
		first.InsertedCompanies != 2 || first.UpdatedCompanies != 3 || first.DiscoveredCompanies != 5 ||
		first.RunID != "run-4dw" || first.DurationMs != 1000 || first.Status != "completed" || first.CompletedAt == nil {
		t.Fatalf("unexpected persisted 4dayweek stats: %+v", first)
	}
	if response.CompletedAt == nil || !response.CompletedAt.AsTime().Equal(now) {
		t.Fatalf("expected overall completed_at %v, got %v", now, response.CompletedAt)
	}
}

func TestGetWorkflowCumulativeJobsReadsSplitCounters(t *testing.T) {
	setTestGlobals(t)
	setStatsDocProvider(bson.M{
		"_id":                 workflowCountersDocID,
		workflowCountersField: bson.M{workflowCrawlerATSExtraction: 12},
		insertedJobsByWorkflowField: bson.M{
			workflowCrawlerATSExtraction: 8,
		},
		updatedJobsByWorkflowField: bson.M{
			workflowCrawlerATSExtraction: 4,
		},
		discoveredCompaniesByWorkflowField: bson.M{
			workflowCrawler4DayWeek: 6,
		},
		insertedCompaniesByWorkflowField: bson.M{
			workflowCrawler4DayWeek: 2,
		},
		updatedCompaniesByWorkflowField: bson.M{
			workflowCrawler4DayWeek: 4,
		},
	})

	c, w := testctx.CreateGinTestContext(http.MethodGet, "/api/crawls/workflow-cumulative-jobs", nil)
	GetWorkflowCumulativeJobs(c)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var response workflowCumulativeJobsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	byID := map[string]workflowCumulativeJobsItem{}
	for _, item := range response.Workflows {
		byID[item.WorkflowID] = item
	}
	ats := byID[workflowCrawlerATSExtraction]
	if ats.DiscoveredJobsCumulative != 12 || ats.InsertedJobsCumulative != 8 || ats.UpdatedJobsCumulative != 4 {
		t.Fatalf("unexpected ATS cumulative counters: %+v", ats)
	}
	fourDay := byID[workflowCrawler4DayWeek]
	if fourDay.DiscoveredCompaniesCumulative != 6 || fourDay.InsertedCompaniesCumulative != 2 || fourDay.UpdatedCompaniesCumulative != 4 {
		t.Fatalf("unexpected 4dayweek company cumulative counters: %+v", fourDay)
	}
}

func TestAdminWorkflowRunsFiltersSortsAndLimits(t *testing.T) {
	setTestGlobals(t)
	now := time.Now().UTC().Truncate(time.Second)
	setStatsDocProvider(bson.M{
		"_id": lastRunsDocID,
		"history_by_workflow": bson.M{
			workflowCrawlerATSExtraction: bson.A{
				bson.M{"run_id": "ats-old", "workflow_run_id": "wf-1", "status": "failed", "completed_at": now.Add(-time.Hour), "reason": "run_failed"},
				bson.M{"run_id": "ats-new", "workflow_run_id": "wf-2", "status": "completed", "completed_at": now.Add(-time.Minute), "inserted_jobs": 2, "updated_jobs": 1},
			},
			workflowCrawlerLevelsfyi: bson.A{
				bson.M{"run_id": "lvl-new", "workflow_run_id": "wf-3", "status": "completed", "completed_at": now, "inserted_jobs": 1, "updated_jobs": 1, "inserted_companies": 1, "updated_companies": 1},
			},
		},
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/workflow-runs", GetAdminWorkflowRuns)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/crawls/workflow-runs?limit=2", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var response workflowRunsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(response.Runs) != 2 {
		t.Fatalf("expected 2 runs, got %+v", response.Runs)
	}
	if response.Runs[0].RunID != "lvl-new" || response.Runs[1].RunID != "ats-new" {
		t.Fatalf("expected newest runs first, got %+v", response.Runs)
	}

	reqFiltered := httptest.NewRequest(http.MethodGet, "/api/admin/crawls/workflow-runs?workflow_id=crawler_ats_job_extraction", nil)
	recFiltered := httptest.NewRecorder()
	router.ServeHTTP(recFiltered, reqFiltered)
	if recFiltered.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recFiltered.Code)
	}
	var filtered workflowRunsResponse
	if err := json.Unmarshal(recFiltered.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("decode filtered response: %v", err)
	}
	if len(filtered.Runs) != 2 || filtered.Runs[0].RunID != "ats-new" || filtered.Runs[1].Status != "failed" {
		t.Fatalf("unexpected filtered runs: %+v", filtered.Runs)
	}

	reqBad := httptest.NewRequest(http.MethodGet, "/api/admin/crawls/workflow-runs?limit=nope", nil)
	recBad := httptest.NewRecorder()
	router.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid limit, got %d", recBad.Code)
	}
}

func TestAdminWorkflowRunsReturnsEmptyWhenDocMissing(t *testing.T) {
	setTestGlobals(t)
	SetMongoClientProvider(func() MongoClientIface {
		collection := &mockMongoCollection{
			findOneFn: func(ctx context.Context, filter interface{}) MongoSingleResultIface {
				return &mockMongoSingleResult{decodeFn: func(v interface{}) error { return mongo.ErrNoDocuments }}
			},
		}
		return &mockMongoClient{
			db: &mockMongoDatabase{
				collections: map[string]MongoCollectionIface{
					statsCollectionName: collection,
				},
			},
		}
	})
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/admin/crawls/workflow-runs", GetAdminWorkflowRuns)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/crawls/workflow-runs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var response workflowRunsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Runs == nil || len(response.Runs) != 0 {
		t.Fatalf("expected empty runs array, got %+v", response.Runs)
	}
}
