package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const userDatabasePrefix = "cover_letter_"

type UserDatabase struct {
	Name   string
	UserID string
}

type Repository interface {
	ListUserDatabases(ctx context.Context) ([]UserDatabase, error)
	LoadGlobalJobs(ctx context.Context) (map[string]bson.M, error)
	LoadUserScores(ctx context.Context, databaseName string) ([]bson.M, error)
	LoadUserSettings(ctx context.Context, databaseName string) (email string, verified bool, err error)
	ListDueAlerts(ctx context.Context, databaseName string, now time.Time) ([]*common.JobAlert, error)
	LoadSnapshot(ctx context.Context, databaseName string, alertID string) (*common.JobAlertSnapshot, error)
	SaveEvaluation(ctx context.Context, databaseName string, alertID string, snapshot *common.JobAlertSnapshot, sets bson.M) error
	AdvanceNextRun(ctx context.Context, databaseName string, alertID string, nextRun time.Time) error
}

type MongoRepository struct {
	client       *mongo.Client
	globalDBName string
}

func NewMongoRepository(client *mongo.Client) *MongoRepository {
	globalName := strings.TrimSpace(os.Getenv("DB_NAME"))
	if globalName == "" {
		globalName = "cover_letter_global"
	}
	return &MongoRepository{client: client, globalDBName: globalName}
}

func (r *MongoRepository) ListUserDatabases(ctx context.Context) ([]UserDatabase, error) {
	names, err := r.client.ListDatabaseNames(ctx, bson.M{"name": bson.M{"$regex": "^" + userDatabasePrefix}})
	if err != nil {
		return nil, err
	}
	databases := []UserDatabase{}
	for _, name := range names {
		if name == "cover_letter_global" || name == r.globalDBName || name == userDatabasePrefix {
			continue
		}
		userID := strings.TrimPrefix(name, userDatabasePrefix)
		if userID == "" || userID == "global" {
			continue
		}
		databases = append(databases, UserDatabase{Name: name, UserID: userID})
	}
	return databases, nil
}

func (r *MongoRepository) LoadGlobalJobs(ctx context.Context) (map[string]bson.M, error) {
	collection := r.client.Database(r.globalDBName).Collection("job-descriptions")
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$lookup": bson.M{"from": "companies", "localField": "company", "foreignField": "_id", "as": "companyInfo"}},
		bson.M{"$unwind": bson.M{"path": "$companyInfo", "preserveNullAndEmptyArrays": true}},
	})
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	jobs := map[string]bson.M{}
	for cursor.Next(ctx) {
		var doc bson.M
		if err := cursor.Decode(&doc); err != nil {
			return nil, err
		}
		normalized := jobfilter.NormalizeJobDoc(doc)
		id := jobfilter.StringValue(normalized["id"])
		if id != "" {
			jobs[id] = normalized
		}
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return jobs, nil
}

func (r *MongoRepository) LoadUserScores(ctx context.Context, databaseName string) ([]bson.M, error) {
	collection := r.client.Database(databaseName).Collection("job-preference-scores")
	cursor, err := collection.Aggregate(ctx, bson.A{})
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	scores := []bson.M{}
	for cursor.Next(ctx) {
		var doc bson.M
		if err := cursor.Decode(&doc); err != nil {
			return nil, err
		}
		jobfilter.NormalizeScoreDoc(doc)
		scores = append(scores, doc)
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return scores, nil
}

func (r *MongoRepository) LoadUserSettings(ctx context.Context, databaseName string) (string, bool, error) {
	collection := r.client.Database(databaseName).Collection("user_settings")
	var settings common.UserSettings
	err := collection.FindOne(ctx, bson.M{"_id": "default"}).Decode(&settings)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return settings.GetEmail(), settings.GetEmailVerified(), nil
}

func (r *MongoRepository) ListDueAlerts(ctx context.Context, databaseName string, now time.Time) ([]*common.JobAlert, error) {
	collection := r.client.Database(databaseName).Collection("job_alerts")
	filter := bson.M{
		"enabled":     true,
		"next_run_at": bson.M{"$lte": timestamppb.New(now.UTC())},
	}
	cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{Key: "next_run_at", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)

	alerts := []*common.JobAlert{}
	for cursor.Next(ctx) {
		var alert common.JobAlert
		if err := cursor.Decode(&alert); err != nil {
			return nil, err
		}
		alerts = append(alerts, &alert)
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	return alerts, nil
}

func (r *MongoRepository) LoadSnapshot(ctx context.Context, databaseName string, alertID string) (*common.JobAlertSnapshot, error) {
	collection := r.client.Database(databaseName).Collection("job_alert_snapshots")
	var snapshot common.JobAlertSnapshot
	err := collection.FindOne(ctx, bson.M{"alert_id": alertID}).Decode(&snapshot)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (r *MongoRepository) AdvanceNextRun(ctx context.Context, databaseName string, alertID string, nextRun time.Time) error {
	result, err := r.client.Database(databaseName).Collection("job_alerts").UpdateOne(
		ctx,
		bson.M{"_id": alertID},
		bson.M{"$set": bson.M{"next_run_at": timestamppb.New(nextRun.UTC())}},
	)
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return errors.New("alert not found while advancing next run")
	}
	return nil
}

func (r *MongoRepository) SaveEvaluation(ctx context.Context, databaseName string, alertID string, snapshot *common.JobAlertSnapshot, sets bson.M) error {
	database := r.client.Database(databaseName)
	result, err := database.Collection("job_alerts").UpdateOne(ctx, bson.M{"_id": alertID}, bson.M{"$set": sets})
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return errors.New("alert not found while saving evaluation")
	}
	snapshot.AlertId = alertID
	_, err = database.Collection("job_alert_snapshots").ReplaceOne(
		ctx,
		bson.M{"alert_id": alertID},
		snapshot,
		options.Replace().SetUpsert(true),
	)
	return err
}
