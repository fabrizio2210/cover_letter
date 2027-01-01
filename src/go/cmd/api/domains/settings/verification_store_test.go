package settings

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"github.com/go-redis/redis/v8"
)

func newVerificationTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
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

func TestRedisVerificationStoreTargetLimitsAcrossUsers(t *testing.T) {
	server, client := newVerificationTestRedis(t)
	store := NewRedisVerificationStore(client)
	ctx := context.Background()
	t.Setenv("EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS", "300")
	t.Setenv("EMAIL_VERIFICATION_TARGET_DAILY_LIMIT", "2")
	t.Setenv("EMAIL_VERIFICATION_USER_DAILY_LIMIT", "100")

	first, err := store.BeginSend(ctx, "user-a", VerificationChallenge{ID: "c1", EmailDigest: "d-a", TargetDigest: "target-1", CodeMAC: "m1"})
	if err != nil || !first.Allowed {
		t.Fatalf("expected first send allowed, got %#v err=%v", first, err)
	}
	if ttl := server.TTL(targetCooldownKey("target-1")); ttl <= 0 || ttl > 5*time.Minute {
		t.Fatalf("expected target cooldown TTL, got %v", ttl)
	}
	if ttl := server.TTL(targetDailySendsKey("target-1")); ttl <= 0 {
		t.Fatalf("expected target daily TTL, got %v", ttl)
	}

	blocked, err := store.BeginSend(ctx, "user-b", VerificationChallenge{ID: "c2", EmailDigest: "d-b", TargetDigest: "target-1", CodeMAC: "m2"})
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Allowed || blocked.Reason != sendLimitTargetCool || blocked.RetryAfter <= 0 {
		t.Fatalf("expected target cooldown denial, got %#v", blocked)
	}

	server.FastForward(5*time.Minute + time.Second)
	second, err := store.BeginSend(ctx, "user-b", VerificationChallenge{ID: "c3", EmailDigest: "d-b", TargetDigest: "target-1", CodeMAC: "m3"})
	if err != nil || !second.Allowed {
		t.Fatalf("expected second target send allowed, got %#v err=%v", second, err)
	}
	server.FastForward(5*time.Minute + time.Second)
	third, err := store.BeginSend(ctx, "user-c", VerificationChallenge{ID: "c4", EmailDigest: "d-c", TargetDigest: "target-1", CodeMAC: "m4"})
	if err != nil {
		t.Fatal(err)
	}
	if third.Allowed || third.Reason != sendLimitTargetDaily || third.RetryAfter <= 0 || third.RetryAfter > 24*time.Hour {
		t.Fatalf("expected target daily denial, got %#v", third)
	}
}

func TestRedisVerificationStoreUserDailyLimitAndRollback(t *testing.T) {
	server, client := newVerificationTestRedis(t)
	store := NewRedisVerificationStore(client)
	ctx := context.Background()
	t.Setenv("EMAIL_VERIFICATION_USER_DAILY_LIMIT", "2")
	t.Setenv("EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS", "1")
	t.Setenv("EMAIL_VERIFICATION_TARGET_DAILY_LIMIT", "100")

	first, err := store.BeginSend(ctx, "user-a", VerificationChallenge{ID: "challenge-a", EmailDigest: "user-digest", TargetDigest: "target-a", CodeMAC: "mac"})
	if err != nil || !first.Allowed {
		t.Fatalf("expected first send allowed, got %#v err=%v", first, err)
	}
	server.FastForward(61 * time.Second)
	second, err := store.BeginSend(ctx, "user-a", VerificationChallenge{ID: "challenge-b", EmailDigest: "user-digest", TargetDigest: "target-b", CodeMAC: "mac"})
	if err != nil || !second.Allowed {
		t.Fatalf("expected second send allowed, got %#v err=%v", second, err)
	}

	// Queue failure rollback must release challenge/cooldown and decrement all counters.
	if err := store.RollbackSend(ctx, "user-a", "challenge-b", "target-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Get(ctx, targetCooldownKey("target-b")).Result(); err != redis.Nil {
		t.Fatalf("expected target cooldown removed, got err=%v", err)
	}
	if count, _ := client.Get(ctx, dailySendsKey("user-a")).Result(); count != "1" {
		t.Fatalf("expected user daily count 1 after rollback, got %q", count)
	}
	if count, _ := client.Get(ctx, targetDailySendsKey("target-b")).Result(); count != "" {
		t.Fatalf("expected target daily counter removed, got %q", count)
	}
	afterRollback, err := store.BeginSend(ctx, "user-a", VerificationChallenge{ID: "challenge-c", EmailDigest: "user-digest", TargetDigest: "target-c", CodeMAC: "mac"})
	if err != nil || !afterRollback.Allowed {
		t.Fatalf("expected send allowed after rollback freed daily budget, got %#v err=%v", afterRollback, err)
	}
	server.FastForward(61 * time.Second)
	third, err := store.BeginSend(ctx, "user-a", VerificationChallenge{ID: "challenge-d", EmailDigest: "user-digest", TargetDigest: "target-d", CodeMAC: "mac"})
	if err != nil {
		t.Fatal(err)
	}
	if third.Allowed || third.Reason != sendLimitDaily || third.RetryAfter <= 0 {
		t.Fatalf("expected user daily denial, got %#v", third)
	}
}

func TestVerificationTargetDigestHidesEmailAndIsCrossUserStable(t *testing.T) {
	now := time.Now().UTC()
	handlers := newTestVerificationHandlers(newFakeVerificationStore(now), &fakeEmailQueue{}, now)
	first := handlers.emailTargetDigest("owner@example.com")
	second := handlers.emailTargetDigest("owner@example.com")
	other := handlers.emailTargetDigest("other@example.com")
	if first == "" || strings.Contains(first, "owner") || strings.Contains(first, "@") {
		t.Fatalf("unexpected target digest %q", first)
	}
	if first != second {
		t.Fatal("target digest must be deterministic across users")
	}
	if first == other {
		t.Fatal("target digest must differ by email")
	}
	if first == handlers.emailDigest("user-a", "owner@example.com") {
		t.Fatal("target digest must be domain-separated from user email digest")
	}
}

func TestSendCodeReturns429ForDailyAndTargetLimitReasons(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(*fakeVerificationStore, time.Time)
		wantRetry float64
	}{
		{
			name: "user daily limit",
			setup: func(store *fakeVerificationStore, now time.Time) {
				store.dailySends = resolveVerificationUserDailyLimit()
				store.dailyWindowStart = now
			},
			wantRetry: 86400,
		},
		{
			name: "target cooldown",
			setup: func(store *fakeVerificationStore, now time.Time) {
				store.targetCooldown["target"] = now.Add(2 * time.Minute)
			},
			wantRetry: 120,
		},
		{
			name: "target daily limit",
			setup: func(store *fakeVerificationStore, now time.Time) {
				store.targetDaily["target"] = resolveVerificationTargetDailyLimit()
				store.targetDailyStart["target"] = now
			},
			wantRetry: 86400,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, now := setupSettingsTest(t)
			seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
			store := newFakeVerificationStore(now)
			target := "target"
			tc.setup(store, now)
			// Ensure the stored challenge's target digest mapping matches the setup when needed.
			if tc.name == "target cooldown" {
				// Use the actual digest computed by the handler for the saved email.
				handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
				target = handlers.emailTargetDigest("owner@example.com")
				store.targetCooldown[target] = now.Add(2 * time.Minute)
			}
			if tc.name == "target daily limit" {
				handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
				target = handlers.emailTargetDigest("owner@example.com")
				store.targetDaily[target] = resolveVerificationTargetDailyLimit()
				store.targetDailyStart[target] = now
			}
			handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
			context, recorder := newSettingsContext(t, http.MethodPost, "", "user-a")
			handlers.SendCode(context)
			if recorder.Code != http.StatusTooManyRequests {
				t.Fatalf("expected 429, got %d body=%s", recorder.Code, recorder.Body.String())
			}
			body := decodeBody(t, recorder)
			if body["error"] != "Too many verification emails requested. Try again later" {
				t.Fatalf("unexpected error body: %#v", body)
			}
			if body["retry_after_seconds"] == nil || body["retry_after_seconds"].(float64) <= 0 {
				t.Fatalf("expected retry_after_seconds, got %#v", body)
			}
		})
	}
}

func TestEmailQueueEnforcesDepthCap(t *testing.T) {
	_, client := newVerificationTestRedis(t)
	queue := emailqueue.NewRedisQueueWithMaxDepth(client, "emails_to_send", 2)
	ctx := context.Background()
	envelope := emailqueue.EmailEnvelope{
		Type:    "otp",
		To:      "owner@example.com",
		Subject: "Verify",
		HTML:    "<p>code</p>",
	}

	if err := queue.Enqueue(ctx, envelope); err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	if err := queue.Enqueue(ctx, envelope); err != nil {
		t.Fatalf("second enqueue: %v", err)
	}
	if err := queue.Enqueue(ctx, envelope); !errors.Is(err, emailqueue.ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}
	if depth, err := client.LLen(ctx, "emails_to_send").Result(); err != nil || depth != 2 {
		t.Fatalf("expected queue depth 2, got %d err=%v", depth, err)
	}
}
