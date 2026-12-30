package settings

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	collectionName     = "user_settings"
	settingsDocumentID = "default"
	maxEmailLength     = 254
	maxLocalPartLength = 64
)

type MongoClientIface interface {
	Database(name string) MongoDatabaseIface
}

type MongoDatabaseIface interface {
	Collection(name string) MongoCollectionIface
}

type MongoCollectionIface interface {
	FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface
	UpdateOne(ctx context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error)
}

type MongoSingleResultIface interface {
	Decode(v interface{}) error
}

var getMongoClient = func() MongoClientIface {
	return &realMongoClient{client: db.GetDB()}
}

var nowFunc = time.Now

// SetMongoClientProvider allows wrapper packages and tests to inject a custom client.
func SetMongoClientProvider(provider func() MongoClientIface) {
	if provider == nil {
		return
	}
	getMongoClient = provider
}

type realMongoClient struct{ client *mongo.Client }

func (r *realMongoClient) Database(name string) MongoDatabaseIface {
	return &realMongoDatabase{db: r.client.Database(name)}
}

type realMongoDatabase struct{ db *mongo.Database }

func (r *realMongoDatabase) Collection(name string) MongoCollectionIface {
	return &realMongoCollection{col: r.db.Collection(name)}
}

type realMongoCollection struct{ col *mongo.Collection }

func (r *realMongoCollection) FindOne(ctx context.Context, filter interface{}) MongoSingleResultIface {
	return r.col.FindOne(ctx, filter)
}

func (r *realMongoCollection) UpdateOne(ctx context.Context, filter interface{}, update interface{}, opts ...*options.UpdateOptions) (*mongo.UpdateResult, error) {
	return r.col.UpdateOne(ctx, filter, update, opts...)
}

// GetSettings returns the authenticated user's settings. A missing document is
// represented by defaults and is not created by this read.
func GetSettings(c *gin.Context) {
	collection, ok := settingsCollection(c)
	if !ok {
		return
	}

	settings, found, err := loadSettings(collection)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch settings"})
		return
	}
	if !found {
		settings = &models.UserSettings{}
	}

	c.JSON(http.StatusOK, settingsResponse(settings))
}

// SetEmail stores a normalized email address for the authenticated user.
// Changing the address resets verification state; saving the same address is a no-op.
func SetEmail(c *gin.Context) {
	collection, ok := settingsCollection(c)
	if !ok {
		return
	}

	var request models.UpdateUserSettingsEmailRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	email, valid := normalizeAndValidateEmail(request.GetEmail())
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid email address"})
		return
	}

	existing, found, err := loadSettings(collection)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save settings"})
		return
	}
	if found && existing.GetEmail() == email {
		c.JSON(http.StatusOK, settingsResponse(existing))
		return
	}

	now := timestamppb.New(nowFunc().UTC())
	update := bson.M{
		"$set": bson.M{
			"email":          email,
			"email_verified": false,
			"updated_at":     now,
		},
		"$setOnInsert": bson.M{
			"created_at": now,
		},
		"$unset": bson.M{
			"email_verified_at": "",
		},
	}

	_, err = collection.UpdateOne(
		context.Background(),
		bson.M{"_id": settingsDocumentID},
		update,
		options.Update().SetUpsert(true),
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save settings"})
		return
	}

	saved, found, err := loadSettings(collection)
	if err != nil || !found {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save settings"})
		return
	}

	c.JSON(http.StatusOK, settingsResponse(saved))
}

// DeleteEmail removes the authenticated user's email and resets verification state.
func DeleteEmail(c *gin.Context) {
	collection, ok := settingsCollection(c)
	if !ok {
		return
	}

	existing, found, err := loadSettings(collection)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to remove email"})
		return
	}
	if !found {
		c.JSON(http.StatusOK, settingsResponse(&models.UserSettings{}))
		return
	}
	if existing.GetEmail() == "" && !existing.GetEmailVerified() && existing.GetEmailVerifiedAt() == nil {
		c.JSON(http.StatusOK, settingsResponse(existing))
		return
	}

	now := timestamppb.New(nowFunc().UTC())
	update := bson.M{
		"$set": bson.M{
			"email":          "",
			"email_verified": false,
			"updated_at":     now,
		},
		"$unset": bson.M{
			"email_verified_at": "",
		},
	}

	if _, err := collection.UpdateOne(context.Background(), bson.M{"_id": settingsDocumentID}, update); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to remove email"})
		return
	}

	saved, found, err := loadSettings(collection)
	if err != nil || !found {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to remove email"})
		return
	}

	c.JSON(http.StatusOK, settingsResponse(saved))
}

func settingsCollection(c *gin.Context) (MongoCollectionIface, bool) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return nil, false
	}

	return settingsCollectionForUser(userID), true
}

func settingsCollectionForUser(userID string) MongoCollectionIface {
	dbName := db.GetDatabaseName(collectionName, userID)
	return getMongoClient().Database(dbName).Collection(collectionName)
}

func authenticatedUserID(c *gin.Context) (string, bool) {
	userIDValue, exists := c.Get("userId")
	userID, ok := userIDValue.(string)
	if !exists || !ok || strings.TrimSpace(userID) == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return "", false
	}
	return userID, true
}

func loadSettings(collection MongoCollectionIface) (*models.UserSettings, bool, error) {
	var settings models.UserSettings
	err := collection.FindOne(
		context.Background(),
		bson.M{"_id": settingsDocumentID},
	).Decode(&settings)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &settings, true, nil
}

func normalizeAndValidateEmail(raw string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || len(normalized) > maxEmailLength {
		return "", false
	}

	at := strings.LastIndex(normalized, "@")
	if at <= 0 || at == len(normalized)-1 || at > maxLocalPartLength {
		return "", false
	}

	parsed, err := mail.ParseAddress(normalized)
	if err != nil || parsed.Name != "" || parsed.Address != normalized {
		return "", false
	}

	return normalized, true
}

func settingsResponse(settings *models.UserSettings) gin.H {
	return gin.H{
		"email":             settings.GetEmail(),
		"email_verified":    settings.GetEmailVerified(),
		"email_verified_at": settings.GetEmailVerifiedAt(),
		"created_at":        settings.GetCreatedAt(),
		"updated_at":        settings.GetUpdatedAt(),
	}
}
