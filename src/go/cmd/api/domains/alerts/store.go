package alerts

import (
	"context"
	"errors"
	"os"
	"sort"
	"strconv"
	"sync"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

var ErrNotFound = errors.New("alert not found")

// Store is the persistence boundary for per-user alerts. Tests provide an
// in-memory implementation; production uses MongoStore.
type Store interface {
	EnsureIndexes(ctx context.Context, userID string) error
	IsEmailVerified(ctx context.Context, userID string) (bool, error)
	ListAlerts(ctx context.Context, userID string) ([]*common.JobAlert, error)
	CountAlerts(ctx context.Context, userID string) (int64, error)
	GetAlert(ctx context.Context, userID string, id string) (*common.JobAlert, error)
	InsertAlert(ctx context.Context, userID string, alert *common.JobAlert, snapshot *common.JobAlertSnapshot) error
	UpdateAlert(ctx context.Context, userID string, id string, sets bson.M, snapshot *common.JobAlertSnapshot) error
	DeleteAlert(ctx context.Context, userID string, id string) error
	DeleteAlertsByIdentity(ctx context.Context, userID string, identityID string) error
}

type MongoStore struct {
	client  *mongo.Client
	ensured sync.Map
}

func NewMongoStore(client *mongo.Client) *MongoStore {
	return &MongoStore{client: client}
}

func (s *MongoStore) database(userID string) *mongo.Database {
	return s.client.Database(db.GetDatabaseName("job_alerts", userID))
}

func (s *MongoStore) EnsureIndexes(ctx context.Context, userID string) error {
	if _, ok := s.ensured.Load(userID); ok {
		return nil
	}
	database := s.database(userID)
	alerts := database.Collection("job_alerts")
	if _, err := alerts.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "enabled", Value: 1}, {Key: "next_run_at", Value: 1}},
			Options: options.Index().SetName("enabled_next_run_at"),
		},
		{
			Keys:    bson.D{{Key: "filter.identity_id", Value: 1}},
			Options: options.Index().SetName("filter_identity_id"),
		},
	}); err != nil {
		return err
	}
	snapshots := database.Collection("job_alert_snapshots")
	if _, err := snapshots.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "alert_id", Value: 1}},
		Options: options.Index().SetName("alert_id_unique").SetUnique(true),
	}); err != nil {
		return err
	}
	s.ensured.Store(userID, struct{}{})
	return nil
}

func (s *MongoStore) IsEmailVerified(ctx context.Context, userID string) (bool, error) {
	collection := s.client.Database(db.GetDatabaseName("user_settings", userID)).Collection("user_settings")
	var settings common.UserSettings
	err := collection.FindOne(ctx, bson.M{"_id": "default"}).Decode(&settings)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return settings.GetEmail() != "" && settings.GetEmailVerified(), nil
}

func (s *MongoStore) ListAlerts(ctx context.Context, userID string) ([]*common.JobAlert, error) {
	collection := s.database(userID).Collection("job_alerts")
	cursor, err := collection.Find(ctx, bson.M{})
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
	sort.SliceStable(alerts, func(i, j int) bool {
		left := alerts[i].GetCreatedAt().AsTime()
		right := alerts[j].GetCreatedAt().AsTime()
		if left.Equal(right) {
			return alerts[i].GetId() > alerts[j].GetId()
		}
		return left.After(right)
	})
	return alerts, nil
}

func (s *MongoStore) CountAlerts(ctx context.Context, userID string) (int64, error) {
	return s.database(userID).Collection("job_alerts").CountDocuments(ctx, bson.M{})
}

func (s *MongoStore) GetAlert(ctx context.Context, userID string, id string) (*common.JobAlert, error) {
	var alert common.JobAlert
	err := s.database(userID).Collection("job_alerts").FindOne(ctx, bson.M{"_id": id}).Decode(&alert)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &alert, nil
}

func (s *MongoStore) InsertAlert(ctx context.Context, userID string, alert *common.JobAlert, snapshot *common.JobAlertSnapshot) error {
	database := s.database(userID)
	if _, err := database.Collection("job_alerts").InsertOne(ctx, alert); err != nil {
		return err
	}
	if snapshot != nil {
		if _, err := database.Collection("job_alert_snapshots").InsertOne(ctx, snapshot); err != nil {
			_, _ = database.Collection("job_alerts").DeleteOne(ctx, bson.M{"_id": alert.GetId()})
			return err
		}
	}
	return nil
}

func (s *MongoStore) UpdateAlert(ctx context.Context, userID string, id string, sets bson.M, snapshot *common.JobAlertSnapshot) error {
	database := s.database(userID)
	result, err := database.Collection("job_alerts").UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": sets})
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return ErrNotFound
	}
	if snapshot != nil {
		_, err = database.Collection("job_alert_snapshots").ReplaceOne(
			ctx,
			bson.M{"alert_id": id},
			snapshot,
			options.Replace().SetUpsert(true),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *MongoStore) DeleteAlert(ctx context.Context, userID string, id string) error {
	database := s.database(userID)
	result, err := database.Collection("job_alerts").DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return err
	}
	if result.DeletedCount == 0 {
		return ErrNotFound
	}
	if _, err := database.Collection("job_alert_snapshots").DeleteOne(ctx, bson.M{"alert_id": id}); err != nil {
		return err
	}
	return nil
}

func (s *MongoStore) DeleteAlertsByIdentity(ctx context.Context, userID string, identityID string) error {
	database := s.database(userID)
	cursor, err := database.Collection("job_alerts").Find(ctx, bson.M{"filter.identity_id": identityID})
	if err != nil {
		return err
	}
	alertIDs := []string{}
	for cursor.Next(ctx) {
		var alert common.JobAlert
		if err := cursor.Decode(&alert); err != nil {
			_ = cursor.Close(ctx)
			return err
		}
		alertIDs = append(alertIDs, alert.GetId())
	}
	if err := cursor.Err(); err != nil {
		_ = cursor.Close(ctx)
		return err
	}
	if err := cursor.Close(ctx); err != nil {
		return err
	}
	if len(alertIDs) == 0 {
		return nil
	}
	if _, err := database.Collection("job_alerts").DeleteMany(ctx, bson.M{"_id": bson.M{"$in": alertIDs}}); err != nil {
		return err
	}
	if _, err := database.Collection("job_alert_snapshots").DeleteMany(ctx, bson.M{"alert_id": bson.M{"$in": alertIDs}}); err != nil {
		return err
	}
	return nil
}

func scheduleConfigFromEnv() (int, int, error) {
	hour := 8
	if raw := os.Getenv("ALERT_DIGEST_HOUR_UTC"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, errors.New("invalid ALERT_DIGEST_HOUR_UTC")
		}
		hour = parsed
	}
	weekday := 1
	if raw := os.Getenv("ALERT_WEEKLY_DAY_UTC"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, errors.New("invalid ALERT_WEEKLY_DAY_UTC")
		}
		weekday = parsed
	}
	return hour, weekday, nil
}
