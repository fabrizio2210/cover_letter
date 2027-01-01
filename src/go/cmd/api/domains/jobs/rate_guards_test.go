package jobs

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	apptest "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/fabrizio2210/cover_letter/src/go/internal/retirementqueue"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestJobRateEnvResolvers(t *testing.T) {
	t.Setenv("SCORING_RATE_LIMIT_PER_HOUR", "")
	t.Setenv("SCORING_RATE_LIMIT_PER_DAY", "")
	t.Setenv("RETIREMENT_CHECK_RATE_LIMIT_PER_HOUR", "")
	t.Setenv("RETIREMENT_CHECK_COOLDOWN_SECONDS", "")
	if resolveScoringRateLimitPerHour() != 20 || resolveScoringRateLimitPerDay() != 100 || resolveRetirementCheckRateLimitPerHour() != 15 || resolveRetirementCheckCooldownSeconds() != 3600 {
		t.Fatal("unexpected default job rate limits")
	}
	t.Setenv("SCORING_RATE_LIMIT_PER_HOUR", "2")
	t.Setenv("SCORING_RATE_LIMIT_PER_DAY", "3")
	t.Setenv("RETIREMENT_CHECK_RATE_LIMIT_PER_HOUR", "4")
	t.Setenv("RETIREMENT_CHECK_COOLDOWN_SECONDS", "120")
	if resolveScoringRateLimitPerHour() != 2 || resolveScoringRateLimitPerDay() != 3 || resolveRetirementCheckRateLimitPerHour() != 4 || resolveRetirementCheckCooldownSeconds() != 120 {
		t.Fatal("unexpected overridden job rate limits")
	}
	t.Setenv("SCORING_RATE_LIMIT_PER_HOUR", "0")
	t.Setenv("SCORING_RATE_LIMIT_PER_DAY", "bad")
	if resolveScoringRateLimitPerHour() != 20 || resolveScoringRateLimitPerDay() != 100 {
		t.Fatal("expected invalid env values to fall back")
	}
}

func newJobGuardRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, client
}

func TestRedisJobRateGuardFixedWindows(t *testing.T) {
	server, client := newJobGuardRedis(t)
	guard := &redisJobRateGuard{client: client}
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		res, err := guard.Reserve(ctx, scoringRateKeyPrefix, "user-a", 2, 3)
		if err != nil || !res.Allowed {
			t.Fatalf("expected scoring allow %d, got %#v err=%v", i, res, err)
		}
	}
	hourDenied, err := guard.Reserve(ctx, scoringRateKeyPrefix, "user-a", 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if hourDenied.Allowed || hourDenied.RetryAfter <= 0 || hourDenied.RetryAfter > time.Hour {
		t.Fatalf("expected hourly denial, got %#v", hourDenied)
	}
	if ttl := server.TTL(scoringRateKeyPrefix + "hour:user-a"); ttl <= 0 {
		t.Fatalf("expected hourly TTL, got %v", ttl)
	}
	if ttl := server.TTL(scoringRateKeyPrefix + "day:user-a"); ttl <= 0 {
		t.Fatalf("expected daily TTL, got %v", ttl)
	}

	server.FastForward(time.Hour + time.Second)
	allowedAfterHour, err := guard.Reserve(ctx, scoringRateKeyPrefix, "user-a", 2, 3)
	if err != nil || !allowedAfterHour.Allowed {
		t.Fatalf("expected allowed after hour window, got %#v err=%v", allowedAfterHour, err)
	}
	dayDenied, err := guard.Reserve(ctx, scoringRateKeyPrefix, "user-a", 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if dayDenied.Allowed || dayDenied.RetryAfter <= 0 || dayDenied.RetryAfter > 24*time.Hour {
		t.Fatalf("expected daily denial, got %#v", dayDenied)
	}

	other, err := guard.Reserve(ctx, scoringRateKeyPrefix, "user-b", 2, 3)
	if err != nil || !other.Allowed {
		t.Fatalf("expected independent user budget, got %#v err=%v", other, err)
	}

	retirement, err := guard.Reserve(ctx, retirementCheckRateKeyPrefix, "user-a", 1, 0)
	if err != nil || !retirement.Allowed {
		t.Fatalf("expected retirement allow, got %#v err=%v", retirement, err)
	}
	retirementDenied, err := guard.Reserve(ctx, retirementCheckRateKeyPrefix, "user-a", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if retirementDenied.Allowed || retirementDenied.RetryAfter <= 0 {
		t.Fatalf("expected retirement hourly denial, got %#v", retirementDenied)
	}
}

type fakeJobRateGuard struct {
	allowed bool
	retry   time.Duration
	err     error
	calls   int
}

func (f *fakeJobRateGuard) Reserve(_ context.Context, _ string, _ string, _ int, _ int) (jobActionReservation, error) {
	f.calls++
	if f.err != nil {
		return jobActionReservation{}, f.err
	}
	return jobActionReservation{Allowed: f.allowed, RetryAfter: f.retry}, nil
}

func TestJobRateLimitedHandlersReturn429WithoutQueueing(t *testing.T) {
	origFactory := jobRateGuardFactory
	t.Cleanup(func() { jobRateGuardFactory = origFactory })

	for _, endpoint := range []string{"score", "check"} {
		t.Run(endpoint, func(t *testing.T) {
			guard := &fakeJobRateGuard{allowed: false, retry: 42 * time.Second}
			SetJobRateGuardProvider(func() jobRateGuard { return guard })

			jobDescriptions := &mockMongoCollection{
				findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
			}
			cleanup := setMockClient(map[string]*mockMongoCollection{
				"job-descriptions": jobDescriptions,
				"identities":       identityOwnershipCollection(),
			})
			defer cleanup()

			queueCalls := 0
			restoreQueue := setScoringQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
				queueCalls++
				return nil
			})
			defer restoreQueue()
			restoreRetirement := setQueuePushProviderForTest(func(_ context.Context, _ string, _ []byte) error {
				queueCalls++
				return nil
			})
			defer restoreRetirement()

			identityID := primitive.NewObjectID().Hex()
			jobID := primitive.NewObjectID().Hex()
			path := "/api/job-descriptions/id/" + endpoint
			req := newJSONRequest(t, http.MethodPost, path, map[string]string{"identity_id": identityID})
			c, w := apptest.CreateGinTestContext(http.MethodPost, path, req)
			c.Params = gin.Params{{Key: "id", Value: jobID}}
			c.Set("userId", "user-1")
			if endpoint == "score" {
				ScoreJobDescription(c)
			} else {
				CheckJobDescription(c)
			}
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("expected 429, got %d body=%s", w.Code, w.Body.String())
			}
			if w.Header().Get("Retry-After") != "42" {
				t.Fatalf("expected Retry-After=42, got %q", w.Header().Get("Retry-After"))
			}
			var payload map[string]interface{}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload["retry_after_seconds"] != float64(42) {
				t.Fatalf("unexpected retry_after_seconds: %#v", payload)
			}
			if queueCalls != 0 {
				t.Fatalf("expected no queue calls on denied request, got %d", queueCalls)
			}
		})
	}
}

func TestCheckJobDescriptionDeduplicatedStillReturns202(t *testing.T) {
	origFactory := jobRateGuardFactory
	t.Cleanup(func() { jobRateGuardFactory = origFactory })
	SetJobRateGuardProvider(func() jobRateGuard {
		return &fakeJobRateGuard{allowed: true}
	})

	jobDescriptions := &mockMongoCollection{
		findOneResult: &mockMongoSingleResult{doc: bson.M{"_id": primitive.NewObjectID()}},
	}
	cleanup := setMockClient(map[string]*mockMongoCollection{
		"job-descriptions": jobDescriptions,
		"identities":       identityOwnershipCollection(),
	})
	defer cleanup()

	origEnqueue := retirementCheckEnqueue
	t.Cleanup(func() { retirementCheckEnqueue = origEnqueue })
	calls := 0
	retirementCheckEnqueue = func(_ context.Context, _ string, _ string, _ []byte, _ time.Duration) (retirementqueue.Result, error) {
		calls++
		return retirementqueue.Result{Enqueued: false, RetryAfter: time.Minute}, nil
	}

	req := newJSONRequest(t, http.MethodPost, "/api/job-descriptions/id/check", map[string]string{"identity_id": primitive.NewObjectID().Hex()})
	c, w := apptest.CreateGinTestContext(http.MethodPost, "/api/job-descriptions/id/check", req)
	c.Params = gin.Params{{Key: "id", Value: primitive.NewObjectID().Hex()}}
	c.Set("userId", "user-1")
	CheckJobDescription(c)
	if w.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d body=%s", w.Code, w.Body.String())
	}
	if calls != 1 {
		t.Fatalf("expected one retirement enqueue attempt, got %d", calls)
	}
}

func TestRetirementQueueHelperDeduplicates(t *testing.T) {
	server, client := newJobGuardRedis(t)
	ctx := context.Background()
	queue := "enrichment_retiring_jobs_queue"

	first, err := retirementqueue.Enqueue(ctx, client, queue, "job-1", []byte(`{"job_id":"job-1"}`), time.Hour)
	if err != nil || !first.Enqueued {
		t.Fatalf("expected first enqueue, got %#v err=%v", first, err)
	}
	second, err := retirementqueue.Enqueue(ctx, client, queue, "job-1", []byte(`{"job_id":"job-1"}`), time.Hour)
	if err != nil || second.Enqueued || second.RetryAfter <= 0 {
		t.Fatalf("expected deduplicated enqueue, got %#v err=%v", second, err)
	}
	if ttl := server.TTL(retirementqueue.CooldownKey("job-1")); ttl <= 0 || ttl > time.Hour {
		t.Fatalf("expected 1h cooldown TTL, got %v", ttl)
	}
	if depth, _ := client.LLen(ctx, queue).Result(); depth != 1 {
		t.Fatalf("expected single queued message, got %d", depth)
	}
	server.FastForward(time.Hour + time.Second)
	third, err := retirementqueue.Enqueue(ctx, client, queue, "job-1", []byte(`{"job_id":"job-1"}`), time.Hour)
	if err != nil || !third.Enqueued {
		t.Fatalf("expected enqueue after cooldown, got %#v err=%v", third, err)
	}
}
