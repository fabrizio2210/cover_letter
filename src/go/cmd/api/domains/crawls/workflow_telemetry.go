package crawls

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	insertedJobsByWorkflowField        = "inserted_jobs_by_workflow"
	updatedJobsByWorkflowField         = "updated_jobs_by_workflow"
	discoveredCompaniesByWorkflowField = "discovered_companies_by_workflow"
	insertedCompaniesByWorkflowField   = "inserted_companies_by_workflow"
	updatedCompaniesByWorkflowField    = "updated_companies_by_workflow"
	lastRunsDocID                      = "crawler_workflow_last_runs"
	defaultWorkflowRunsLimit           = 20
	maxWorkflowRunsLimit               = 50
)

type persistedWorkflowRun struct {
	RunID               string    `bson:"run_id"`
	WorkflowRunID       string    `bson:"workflow_run_id"`
	Status              string    `bson:"status"`
	CompletedAt         time.Time `bson:"completed_at"`
	DurationMs          int64     `bson:"duration_ms"`
	InsertedJobs        int32     `bson:"inserted_jobs"`
	UpdatedJobs         int32     `bson:"updated_jobs"`
	DiscoveredJobs      int32     `bson:"discovered_jobs"`
	InsertedCompanies   int32     `bson:"inserted_companies"`
	UpdatedCompanies    int32     `bson:"updated_companies"`
	DiscoveredCompanies int32     `bson:"discovered_companies"`
	Skipped             int32     `bson:"skipped"`
	Failed              int32     `bson:"failed"`
	Reason              string    `bson:"reason"`
}

type persistedWorkflowLastRunsDoc struct {
	LastCompletedByWorkflow map[string]persistedWorkflowRun   `bson:"last_completed_by_workflow"`
	HistoryByWorkflow       map[string][]persistedWorkflowRun `bson:"history_by_workflow"`
}

type workflowRunItem struct {
	WorkflowID          string                 `json:"workflow_id"`
	RunID               string                 `json:"run_id"`
	WorkflowRunID       string                 `json:"workflow_run_id"`
	Status              string                 `json:"status"`
	CompletedAt         *timestamppb.Timestamp `json:"completed_at"`
	DurationMs          int64                  `json:"duration_ms"`
	InsertedJobs        int32                  `json:"inserted_jobs"`
	UpdatedJobs         int32                  `json:"updated_jobs"`
	DiscoveredJobs      int32                  `json:"discovered_jobs"`
	InsertedCompanies   int32                  `json:"inserted_companies"`
	UpdatedCompanies    int32                  `json:"updated_companies"`
	DiscoveredCompanies int32                  `json:"discovered_companies"`
	Skipped             int32                  `json:"skipped"`
	Failed              int32                  `json:"failed"`
	Reason              string                 `json:"reason,omitempty"`
}

type workflowRunsResponse struct {
	Runs []workflowRunItem `json:"runs"`
}

func readPersistedWorkflowLastRuns(ctx context.Context) (persistedWorkflowLastRunsDoc, bool, error) {
	var doc persistedWorkflowLastRunsDoc
	collection := getMongoClient().
		Database(db.GetDatabaseName(statsCollectionName, "")).
		Collection(statsCollectionName)
	err := collection.FindOne(ctx, bson.M{"_id": lastRunsDocID}).Decode(&doc)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return doc, false, nil
		}
		return doc, false, err
	}
	return doc, true, nil
}

func persistedLastRunWorkflowStats(doc persistedWorkflowLastRunsDoc) (*timestamppb.Timestamp, []lastRunWorkflowStatsItem) {
	items := make([]lastRunWorkflowStatsItem, 0, len(dashboardWorkflowOrder))
	var latest time.Time
	for _, workflowID := range dashboardWorkflowOrder {
		run, ok := doc.LastCompletedByWorkflow[workflowID]
		if !ok {
			continue
		}
		item := workflowRunToLastRunItem(workflowID, run)
		items = append(items, item)
		if !run.CompletedAt.IsZero() && (latest.IsZero() || run.CompletedAt.After(latest)) {
			latest = run.CompletedAt
		}
	}
	if len(items) == 0 {
		return nil, items
	}
	var completedAt *timestamppb.Timestamp
	if !latest.IsZero() {
		completedAt = timestamppb.New(latest)
	}
	return completedAt, items
}

func workflowRunToLastRunItem(workflowID string, run persistedWorkflowRun) lastRunWorkflowStatsItem {
	discoveredJobs := run.DiscoveredJobs
	if discoveredJobs == 0 && (run.InsertedJobs > 0 || run.UpdatedJobs > 0) {
		discoveredJobs = run.InsertedJobs + run.UpdatedJobs
	}
	discoveredCompanies := run.DiscoveredCompanies
	if discoveredCompanies == 0 && (run.InsertedCompanies > 0 || run.UpdatedCompanies > 0) {
		discoveredCompanies = run.InsertedCompanies + run.UpdatedCompanies
	}
	var completedAt *timestamppb.Timestamp
	if !run.CompletedAt.IsZero() {
		completedAt = timestamppb.New(run.CompletedAt)
	}
	status := run.Status
	if status == "" {
		status = "completed"
	}
	return lastRunWorkflowStatsItem{
		WorkflowID:          workflowID,
		DiscoveredJobs:      discoveredJobs,
		DiscoveredCompanies: discoveredCompanies,
		InsertedJobs:        run.InsertedJobs,
		UpdatedJobs:         run.UpdatedJobs,
		InsertedCompanies:   run.InsertedCompanies,
		UpdatedCompanies:    run.UpdatedCompanies,
		RunID:               run.RunID,
		CompletedAt:         completedAt,
		DurationMs:          run.DurationMs,
		Status:              status,
	}
}

func workflowRunToItem(workflowID string, run persistedWorkflowRun) workflowRunItem {
	item := workflowRunToLastRunItem(workflowID, run)
	return workflowRunItem{
		WorkflowID:          item.WorkflowID,
		RunID:               item.RunID,
		WorkflowRunID:       run.WorkflowRunID,
		Status:              item.Status,
		CompletedAt:         item.CompletedAt,
		DurationMs:          item.DurationMs,
		InsertedJobs:        item.InsertedJobs,
		UpdatedJobs:         item.UpdatedJobs,
		DiscoveredJobs:      item.DiscoveredJobs,
		InsertedCompanies:   item.InsertedCompanies,
		UpdatedCompanies:    item.UpdatedCompanies,
		DiscoveredCompanies: item.DiscoveredCompanies,
		Skipped:             run.Skipped,
		Failed:              run.Failed,
		Reason:              run.Reason,
	}
}

func timestampNanos(ts *timestamppb.Timestamp) int64 {
	if ts == nil {
		return 0
	}
	return ts.Seconds*1_000_000_000 + int64(ts.Nanos)
}

func GetAdminWorkflowRuns(c *gin.Context) {
	workflowFilter := strings.TrimSpace(c.Query("workflow_id"))
	limit := defaultWorkflowRunsLimit
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid limit"})
			return
		}
		limit = parsed
		if limit > maxWorkflowRunsLimit {
			limit = maxWorkflowRunsLimit
		}
	}

	doc, found, err := readPersistedWorkflowLastRuns(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load workflow runs"})
		return
	}

	runs := make([]workflowRunItem, 0)
	if found {
		for workflowID, history := range doc.HistoryByWorkflow {
			if workflowFilter != "" && workflowID != workflowFilter {
				continue
			}
			for _, run := range history {
				runs = append(runs, workflowRunToItem(workflowID, run))
			}
		}
	}

	sort.SliceStable(runs, func(i, j int) bool {
		left := timestampNanos(runs[i].CompletedAt)
		right := timestampNanos(runs[j].CompletedAt)
		if left != right {
			return left > right
		}
		if runs[i].WorkflowID != runs[j].WorkflowID {
			return runs[i].WorkflowID < runs[j].WorkflowID
		}
		if runs[i].RunID != runs[j].RunID {
			return runs[i].RunID < runs[j].RunID
		}
		return runs[i].WorkflowRunID < runs[j].WorkflowRunID
	})

	if len(runs) > limit {
		runs = runs[:limit]
	}
	c.JSON(http.StatusOK, workflowRunsResponse{Runs: runs})
}
