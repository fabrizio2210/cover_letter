package crawls

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func signedToken(t *testing.T, secret []byte, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(secret)
	if err != nil {
		t.Fatalf("failed to sign token: %v", err)
	}
	return signed
}

func buildAdminTelemetryRouter(secret []byte) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	admin := router.Group("/api/admin")
	admin.Use(middleware.Admin(secret))
	admin.GET("/crawls/activity-summary", GetAdminActivitySummary)
	admin.GET("/crawls/last-run/workflow-stats", GetAdminLastRunWorkflowStats)
	admin.GET("/crawls/workflow-cumulative-jobs", GetAdminWorkflowCumulativeJobs)
	admin.GET("/crawls/heuristic-careers-summary", GetAdminHeuristicCareersSummary)
	admin.GET("/crawls/job-discovery-summary", GetAdminJobDiscoverySummary)
	admin.GET("/crawls/workflow-runs", GetAdminWorkflowRuns)
	return router
}

func TestAdminCrawlTelemetryRequiresAdminJWT(t *testing.T) {
	setTestGlobals(t)
	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			statsCollectionName: &mockMongoCollection{findOneFn: func(ctx context.Context, filter interface{}) MongoSingleResultIface {
				return &mockMongoSingleResult{decodeFn: func(v interface{}) error { return mongo.ErrNoDocuments }}
			}},
		}}}
	})

	adminSecret := []byte("admin-secret")
	userSecret := []byte("user-secret")
	router := buildAdminTelemetryRouter(adminSecret)

	endpoints := []string{
		"/api/admin/crawls/activity-summary",
		"/api/admin/crawls/last-run/workflow-stats",
		"/api/admin/crawls/workflow-cumulative-jobs",
		"/api/admin/crawls/heuristic-careers-summary",
		"/api/admin/crawls/job-discovery-summary",
		"/api/admin/crawls/workflow-runs",
	}

	adminToken := signedToken(t, adminSecret, jwt.MapClaims{
		"sub":  "admin",
		"role": "admin",
		"exp":  time.Now().Add(time.Hour).Unix(),
	})
	userToken := signedToken(t, userSecret, jwt.MapClaims{
		"sub": "user-1",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	nonAdminAdminSecretToken := signedToken(t, adminSecret, jwt.MapClaims{
		"sub":  "user-1",
		"role": "user",
		"exp":  time.Now().Add(time.Hour).Unix(),
	})

	for _, endpoint := range endpoints {
		t.Run(endpoint+" missing token", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, endpoint, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 without token, got %d", rec.Code)
			}
		})

		t.Run(endpoint+" user token", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, endpoint, nil)
			req.Header.Set("Authorization", "Bearer "+userToken)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for user token, got %d", rec.Code)
			}
		})

		t.Run(endpoint+" non-admin role", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, endpoint, nil)
			req.Header.Set("Authorization", "Bearer "+nonAdminAdminSecretToken)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for non-admin role, got %d", rec.Code)
			}
		})

		t.Run(endpoint+" admin token", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, endpoint, nil)
			req.Header.Set("Authorization", "Bearer "+adminToken)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 for admin token, got %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAdminCrawlTelemetryResponses(t *testing.T) {
	setTestGlobals(t)

	adminSecret := []byte("admin-secret")
	router := buildAdminTelemetryRouter(adminSecret)
	adminToken := signedToken(t, adminSecret, jwt.MapClaims{
		"sub":  "admin",
		"role": "admin",
		"exp":  time.Now().Add(time.Hour).Unix(),
	})

	SetQueueDepthsProvider(func(queueNames map[string]string) map[string]int64 {
		return map[string]int64{
			queueCrawlerTrigger:             3,
			queueCrawlerYCombinator:         1,
			queueJobScoring:                 4,
			queueCrawlerHackerNews:          0,
			queueCrawlerATSExtraction:       0,
			queueCrawlerLevelsfyi:           0,
			queueCrawler4DayWeek:            0,
			queueCrawlerEnrichmentAts:       0,
			queueEnrichmentHeuristicCareers: 6,
			queueEnrichmentRetiringJobs:     2,
		}
	})

	now := time.Now().UTC()
	crawlHub.publish(&models.CrawlProgress{
		RunId:      "r-running",
		IdentityId: "id-1",
		Status:     "running",
		WorkflowId: workflowCrawlerYCombinator,
		Message:    "Discovering companies",
		UpdatedAt:  timestamppb.New(now),
	})
	crawlHub.publish(&models.CrawlProgress{
		RunId:      "r-completed",
		IdentityId: "id-1",
		Status:     "completed",
		WorkflowId: workflowCrawlerATSExtraction,
		Completed:  9,
		UpdatedAt:  timestamppb.New(now.Add(time.Second)),
	})

	SetMongoClientProvider(func() MongoClientIface {
		return &mockMongoClient{db: &mockMongoDatabase{collections: map[string]MongoCollectionIface{
			statsCollectionName: &mockMongoCollection{findOneFn: func(ctx context.Context, filter interface{}) MongoSingleResultIface {
				return &mockMongoSingleResult{decodeFn: func(v interface{}) error {
					target, ok := v.(*bson.M)
					if !ok {
						return mongo.ErrNoDocuments
					}
					*target = bson.M{
						"_id": workflowCountersDocID,
						workflowCountersField: bson.M{
							workflowCrawlerYCombinator:   5,
							workflowCrawlerATSExtraction: 12,
						},
					}
					return nil
				}}
			}},
		}}}
	})

	get := func(endpoint string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, endpoint, nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d body=%s", endpoint, rec.Code, rec.Body.String())
		}
		return rec
	}

	activityRec := get("/api/admin/crawls/activity-summary")
	var activity activitySummaryResponse
	if err := json.Unmarshal(activityRec.Body.Bytes(), &activity); err != nil {
		t.Fatalf("invalid activity summary JSON: %v", err)
	}
	if activity.GlobalQueueDepth.CrawlerTrigger != 3 || activity.GlobalQueueDepth.JobScoring != 4 ||
		activity.GlobalQueueDepth.EnrichmentHeuristicCareers != 6 || activity.GlobalQueueDepth.EnrichmentRetiringJobs != 2 {
		t.Fatalf("unexpected queue depths: %+v", activity.GlobalQueueDepth)
	}
	if len(activity.ActiveWorkflows) != 1 || activity.ActiveWorkflows[0].WorkflowID != workflowCrawlerYCombinator {
		t.Fatalf("unexpected active workflows: %+v", activity.ActiveWorkflows)
	}

	lastRunRec := get("/api/admin/crawls/last-run/workflow-stats")
	var lastRun lastRunWorkflowStatsResponse
	if err := json.Unmarshal(lastRunRec.Body.Bytes(), &lastRun); err != nil {
		t.Fatalf("invalid last run stats JSON: %v", err)
	}
	if lastRun.CompletedAt == nil {
		t.Fatal("expected completed_at to be set")
	}
	if len(lastRun.Workflows) != 1 || lastRun.Workflows[0].WorkflowID != workflowCrawlerATSExtraction || lastRun.Workflows[0].DiscoveredJobs != 9 {
		t.Fatalf("unexpected last run workflows: %+v", lastRun.Workflows)
	}

	cumulativeRec := get("/api/admin/crawls/workflow-cumulative-jobs")
	var cumulative workflowCumulativeJobsResponse
	if err := json.Unmarshal(cumulativeRec.Body.Bytes(), &cumulative); err != nil {
		t.Fatalf("invalid cumulative jobs JSON: %v", err)
	}
	if len(cumulative.Workflows) != len(dashboardWorkflowOrder) {
		t.Fatalf("expected %d workflows, got %d", len(dashboardWorkflowOrder), len(cumulative.Workflows))
	}
	counts := map[string]int32{}
	for _, item := range cumulative.Workflows {
		counts[item.WorkflowID] = item.DiscoveredJobsCumulative
	}
	if counts[workflowCrawlerYCombinator] != 5 || counts[workflowCrawlerATSExtraction] != 12 {
		t.Fatalf("unexpected cumulative counts: %+v", counts)
	}
}
