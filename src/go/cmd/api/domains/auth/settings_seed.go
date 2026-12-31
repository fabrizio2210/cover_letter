package auth

import (
	"context"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type settingsUpdateCollection interface {
	UpdateOne(ctx context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error)
}

var seedSettingsCollection = func(sub string) settingsUpdateCollection {
	databaseName := db.GetDatabaseName("user_settings", sub)
	return db.GetDB().Database(databaseName).Collection("user_settings")
}

// seedVerifiedEmail atomically fills user_settings only when its email is
// missing or empty. A non-empty saved address is never touched.
func seedVerifiedEmail(ctx context.Context, sub string, email string, now time.Time) error {
	return seedVerifiedEmailInCollection(ctx, seedSettingsCollection(sub), email, now)
}

func seedVerifiedEmailInCollection(ctx context.Context, collection settingsUpdateCollection, email string, now time.Time) error {
	timestamp := timestamppb.New(now.UTC())
	_, err := collection.UpdateOne(
		ctx,
		bson.M{
			"_id": "default",
			"$or": []bson.M{
				{"email": bson.M{"$exists": false}},
				{"email": ""},
			},
		},
		bson.M{
			"$set": bson.M{
				"email":             email,
				"email_verified":    true,
				"email_verified_at": timestamp,
				"updated_at":        timestamp,
			},
			"$setOnInsert": bson.M{
				"created_at": timestamp,
			},
		},
		options.Update().SetUpsert(true),
	)
	if mongo.IsDuplicateKeyError(err) {
		// Another request or an existing non-empty document won the race.
		return nil
	}
	return err
}
