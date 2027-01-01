package crawls

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	testctx "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func newTriggerGuardTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	orig := getRedisClient
	getRedisClient = func() *redis.Client { return client }
	t.Cleanup(func() { getRedisClient = orig })
	return server, client
}

func testTriggerPayload(identityID, userID, runID string) *models.CrawlTriggerQueuePayload {
	return &models.CrawlTriggerQueuePayload{
		RunId:         runID,
		IdentityId:    identityID,
		UserId:        userID,
		TriggerSource: "manual",
	}
}

func TestTriggerQueueManualRateLimits(t *testing.T) {
	server, _ := newTriggerGuardTestRedis(t)
	ctx := context.Background()
	queue := "crawler_trigger_queue"
	t.Setenv("CRAWLER_MAX_QUEUED_MANUAL_CRAWLS", "100")
	t.Setenv("CRAWLER_TRIGGER_QUEUE_MAX_DEPTH", "100")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", "3")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", "10")

	for i := 0; i < 3; i++ {
		outcome, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run"))
		if err != nil || outcome.Outcome != "added" {
			t.Fatalf("expected added outcome %d, got %#v err=%v", i, outcome, err)
		}
	}
	denied, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run"))
	if err != nil {
		t.Fatalf("rate limited enqueue: %v", err)
	}
	if denied.Outcome != "rate_hour" || denied.RetryAfter <= 0 || denied.RetryAfter > time.Hour {
		t.Fatalf("expected hourly denial, got %#v", denied)
	}
	if ttl := server.TTL("coverletter:crawler:manual:hour:user-1"); ttl <= 0 {
		t.Fatalf("expected hourly counter TTL, got %v", ttl)
	}

	server.FastForward(time.Hour + time.Second)
	afterHour, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run"))
	if err != nil || afterHour.Outcome != "added" {
		t.Fatalf("expected accepted after hour window, got %#v err=%v", afterHour, err)
	}

	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", "100")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", "2")
	for i := 0; i < 2; i++ {
		outcome, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-2", "run"))
		if err != nil || outcome.Outcome != "added" {
			t.Fatalf("expected user-2 add %d, got %#v err=%v", i, outcome, err)
		}
	}
	dayDenied, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-2", "run"))
	if err != nil {
		t.Fatalf("day limited enqueue: %v", err)
	}
	if dayDenied.Outcome != "rate_day" || dayDenied.RetryAfter <= 0 || dayDenied.RetryAfter > 24*time.Hour {
		t.Fatalf("expected daily denial, got %#v", dayDenied)
	}
}

func TestTriggerQueuePerUserQueuedCap(t *testing.T) {
	_, _ = newTriggerGuardTestRedis(t)
	ctx := context.Background()
	queue := "crawler_trigger_queue"
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", "100")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", "100")
	t.Setenv("CRAWLER_TRIGGER_QUEUE_MAX_DEPTH", "100")
	t.Setenv("CRAWLER_MAX_QUEUED_MANUAL_CRAWLS", "2")

	for i := 0; i < 2; i++ {
		outcome, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run"))
		if err != nil || outcome.Outcome != "added" {
			t.Fatalf("expected queued entry %d, got %#v err=%v", i, outcome, err)
		}
	}
	denied, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run"))
	if err != nil {
		t.Fatalf("queued cap enqueue: %v", err)
	}
	if denied.Outcome != "queued_limit" {
		t.Fatalf("expected queued_limit, got %#v", denied)
	}
	other, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-2", "run"))
	if err != nil || other.Outcome != "added" {
		t.Fatalf("expected independent user budget, got %#v err=%v", other, err)
	}
}

func TestTriggerQueueGlobalDepthAndDuplicate(t *testing.T) {
	server, client := newTriggerGuardTestRedis(t)
	ctx := context.Background()
	queue := "crawler_trigger_queue"
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", "100")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", "100")
	t.Setenv("CRAWLER_MAX_QUEUED_MANUAL_CRAWLS", "100")
	t.Setenv("CRAWLER_TRIGGER_QUEUE_MAX_DEPTH", "2")

	id1 := primitive.NewObjectID().Hex()
	if outcome, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(id1, "user-1", "run-1")); err != nil || outcome.Outcome != "added" {
		t.Fatalf("expected first add, got %#v err=%v", outcome, err)
	}
	if outcome, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-2", "run-2")); err != nil || outcome.Outcome != "added" {
		t.Fatalf("expected second add, got %#v err=%v", outcome, err)
	}
	full, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-3", "run-3"))
	if err != nil {
		t.Fatalf("full enqueue: %v", err)
	}
	if full.Outcome != "queue_full" || full.RetryAfter <= 0 {
		t.Fatalf("expected queue_full, got %#v", full)
	}
	dup, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(id1, "user-1", "run-new"))
	if err != nil {
		t.Fatalf("duplicate enqueue: %v", err)
	}
	if dup.Outcome != "manual_duplicate" || dup.RunID != "run-1" {
		t.Fatalf("expected manual duplicate preserving run id, got %#v", dup)
	}
	if got := len(server.Keys()); got == 0 || client == nil {
		t.Fatal("expected populated test redis")
	}
}

func TestTriggerQueuePromotionAndCooldown(t *testing.T) {
	server, client := newTriggerGuardTestRedis(t)
	ctx := context.Background()
	queue := "crawler_trigger_queue"
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", "100")
	t.Setenv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", "100")
	t.Setenv("CRAWLER_MAX_QUEUED_MANUAL_CRAWLS", "2")

	identityID := primitive.NewObjectID().Hex()
	member := canonicalQueueMember(identityID, "user-1")
	scheduled := testTriggerPayload(identityID, "user-1", "run-scheduled")
	scheduled.TriggerSource = "scheduled"
	raw, err := json.Marshal(scheduled)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.ZAdd(ctx, queue, &redis.Z{Score: float64(scheduledScoreOffsetMS + 1000), Member: member}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.HSet(ctx, queue+":meta", member, string(raw)).Err(); err != nil {
		t.Fatal(err)
	}

	promoted, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(identityID, "user-1", "run-new"))
	if err != nil {
		t.Fatalf("promote enqueue: %v", err)
	}
	if promoted.Outcome != "promoted" || promoted.RunID != "run-scheduled" {
		t.Fatalf("expected promoted scheduled trigger, got %#v", promoted)
	}
	metaRaw, err := client.HGet(ctx, queue+":meta", member).Result()
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]interface{}
	if err := json.Unmarshal([]byte(metaRaw), &meta); err != nil {
		t.Fatalf("decode trigger meta: %v", err)
	}
	if meta["trigger_source"] != "manual" {
		t.Fatalf("expected promoted trigger_source manual, got %#v", meta)
	}
	if err := client.ZRem(ctx, queue, member).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.HDel(ctx, queue+":meta", member).Err(); err != nil {
		t.Fatal(err)
	}

	if err := client.Set(ctx, crawlCooldownKeyPrefix+identityID, "1", 5*time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	cooldown, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(identityID, "user-1", "run-new-2"))
	if err != nil {
		t.Fatalf("cooldown enqueue: %v", err)
	}
	if cooldown.Outcome != "cooldown" || cooldown.RetryAfter <= 0 || cooldown.RetryAfter > 5*time.Minute {
		t.Fatalf("expected cooldown denial, got %#v", cooldown)
	}
	server.FastForward(5*time.Minute + time.Second)
	after, err := defaultTriggerEnqueue(ctx, queue, testTriggerPayload(primitive.NewObjectID().Hex(), "user-1", "run-new-3"))
	if err != nil || after.Outcome != "added" {
		t.Fatalf("expected add after cooldown, got %#v err=%v", after, err)
	}
}

func TestTriggerCrawlLimitResponses(t *testing.T) {
	setTestGlobals(t)
	identityID := primitive.NewObjectID().Hex()
	collection := &mockMongoCollection{findOneFn: func(ctx context.Context, filter interface{}) MongoSingleResultIface {
		return &mockMongoSingleResult{decodeFn: func(v interface{}) error {
			*(v.(*bson.M)) = bson.M{"_id": primitive.NewObjectID(), "roles": bson.A{"backend"}}
			return nil
		}}
	}}
	db := &mockMongoDatabase{collections: map[string]MongoCollectionIface{"identities": collection}}
	SetMongoClientProvider(func() MongoClientIface { return &mockMongoClient{db: db} })

	cases := []struct {
		name      string
		outcome   string
		retry     time.Duration
		wantCode  int
		wantError string
	}{
		{"cooldown", "cooldown", 42 * time.Second, http.StatusTooManyRequests, "Crawl cooldown is active for this identity"},
		{"hour", "rate_hour", 90 * time.Second, http.StatusTooManyRequests, "Manual crawl rate limit exceeded"},
		{"day", "rate_day", 3 * time.Hour, http.StatusTooManyRequests, "Manual crawl rate limit exceeded"},
		{"queued", "queued_limit", time.Minute, http.StatusTooManyRequests, "Too many queued manual crawls"},
		{"full", "queue_full", time.Minute, http.StatusServiceUnavailable, "Crawl queue is saturated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetHubs()
			SetTriggerEnqueueProvider(func(context.Context, string, *models.CrawlTriggerQueuePayload) (triggerEnqueueOutcome, error) {
				return triggerEnqueueOutcome{Outcome: tc.outcome, RetryAfter: tc.retry}, nil
			})
			body := []byte(`{"identity_id":"` + identityID + `"}`)
			req, _ := http.NewRequest(http.MethodPost, "/api/crawls", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			c, w := testctx.CreateGinTestContext(http.MethodPost, "/api/crawls", req)
			c.Set("userId", "user-1")
			TriggerCrawl(c)
			if w.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d body=%s", tc.wantCode, w.Code, w.Body.String())
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After header")
			}
			var payload map[string]interface{}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload["error"] != tc.wantError || payload["retry_after_seconds"] == nil {
				t.Fatalf("unexpected response payload: %#v", payload)
			}
		})
	}
}
