package db

import (
	"context"
	"fmt"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// EnsureGlobalIndexes creates the indexes used by admin discovery aggregates.
// Index creation is idempotent and safe to run on every API startup.
func EnsureGlobalIndexes(ctx context.Context) error {
	client := GetDB()
	if client == nil {
		return fmt.Errorf("mongo client unavailable")
	}
	globalDB := client.Database(globalDBName())

	jobs := globalDB.Collection("job-descriptions")
	if _, err := jobs.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "is_open", Value: 1}, {Key: "created_at.seconds", Value: 1}},
			Options: options.Index().SetName("idx_jobs_open_created_at"),
		},
		{
			Keys:    bson.D{{Key: "is_open", Value: 1}, {Key: "platform", Value: 1}},
			Options: options.Index().SetName("idx_jobs_open_platform"),
		},
		{
			Keys:    bson.D{{Key: "is_open", Value: 1}, {Key: "company", Value: 1}},
			Options: options.Index().SetName("idx_jobs_open_company"),
		},
	}); err != nil {
		return fmt.Errorf("ensure job-descriptions indexes: %w", err)
	}

	companies := globalDB.Collection("companies")
	if _, err := companies.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "ats_provider", Value: 1}, {Key: "ats_slug", Value: 1}},
			Options: options.Index().SetName("idx_companies_ats"),
		},
		{
			Keys: bson.D{
				{Key: "heuristic_careers_enrichment.status", Value: 1},
				{Key: "heuristic_careers_enrichment.next_retry_at", Value: 1},
			},
			Options: options.Index().SetName("idx_companies_heuristic_status_retry"),
		},
	}); err != nil {
		return fmt.Errorf("ensure companies indexes: %w", err)
	}

	return nil
}
