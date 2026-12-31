package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type recordingSettingsCollection struct {
	filter interface{}
	update interface{}
	opts   []*options.UpdateOptions
	err    error
}

func (c *recordingSettingsCollection) UpdateOne(_ context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	c.filter = filter
	c.update = update
	c.opts = opts
	return &mongo.UpdateResult{}, c.err
}

func TestSeedVerifiedEmailConditionallyWritesOnlyEmptyOrMissingEmail(t *testing.T) {
	collection := &recordingSettingsCollection{}
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	if err := seedVerifiedEmailInCollection(context.Background(), collection, "owner@example.com", now); err != nil {
		t.Fatalf("seed: %v", err)
	}

	filter := collection.filter.(bson.M)
	if filter["_id"] != "default" {
		t.Fatalf("unexpected filter: %#v", filter)
	}
	or, ok := filter["$or"].([]bson.M)
	if !ok || len(or) != 2 {
		t.Fatalf("unexpected conditional filter: %#v", filter)
	}
	update := collection.update.(bson.M)
	set := update["$set"].(bson.M)
	if set["email"] != "owner@example.com" || set["email_verified"] != true || set["email_verified_at"] == nil || set["updated_at"] == nil {
		t.Fatalf("unexpected set update: %#v", set)
	}
	setOnInsert := update["$setOnInsert"].(bson.M)
	if setOnInsert["created_at"] == nil {
		t.Fatalf("created_at not set on insert: %#v", setOnInsert)
	}
	if len(collection.opts) != 1 || collection.opts[0].Upsert == nil || !*collection.opts[0].Upsert {
		t.Fatal("seed must use an upsert")
	}
}

func TestSeedVerifiedEmailTreatsDuplicateAsAlreadyPopulated(t *testing.T) {
	duplicate := mongo.WriteException{WriteErrors: mongo.WriteErrors{{Code: 11000}}}
	collection := &recordingSettingsCollection{err: duplicate}
	if err := seedVerifiedEmailInCollection(context.Background(), collection, "owner@example.com", time.Now()); err != nil {
		t.Fatalf("duplicate key should be ignored, got %v", err)
	}

	collection.err = errors.New("storage down")
	if err := seedVerifiedEmailInCollection(context.Background(), collection, "owner@example.com", time.Now()); err == nil {
		t.Fatal("non-duplicate storage error should be returned")
	}
}
