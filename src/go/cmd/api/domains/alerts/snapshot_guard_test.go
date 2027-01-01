package alerts

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	"github.com/go-redis/redis/v8"
)

func TestAlertSnapshotEnvResolvers(t *testing.T) {
	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE", "")
	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY", "")
	t.Setenv("ALERT_MAX_TRACKED_JOBS", "")
	if got := resolveAlertSnapshotRateLimitPerMinute(); got != defaultAlertSnapshotRateLimitPerMinute {
		t.Fatalf("unexpected default per-minute limit: %d", got)
	}
	if got := resolveAlertSnapshotRateLimitPerDay(); got != defaultAlertSnapshotRateLimitPerDay {
		t.Fatalf("unexpected default per-day limit: %d", got)
	}
	if got := resolveAlertMaxTrackedJobs(); got != jobfilter.DefaultMaxTrackedJobs {
		t.Fatalf("unexpected default tracked jobs cap: %d", got)
	}

	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE", "3")
	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY", "30")
	t.Setenv("ALERT_MAX_TRACKED_JOBS", "250")
	if got := resolveAlertSnapshotRateLimitPerMinute(); got != 3 {
		t.Fatalf("expected 3, got %d", got)
	}
	if got := resolveAlertSnapshotRateLimitPerDay(); got != 30 {
		t.Fatalf("expected 30, got %d", got)
	}
	if got := resolveAlertMaxTrackedJobs(); got != 250 {
		t.Fatalf("expected 250, got %d", got)
	}

	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE", "0")
	t.Setenv("ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY", "-1")
	t.Setenv("ALERT_MAX_TRACKED_JOBS", "abc")
	if got := resolveAlertSnapshotRateLimitPerMinute(); got != defaultAlertSnapshotRateLimitPerMinute {
		t.Fatalf("expected fallback per-minute limit, got %d", got)
	}
	if got := resolveAlertSnapshotRateLimitPerDay(); got != defaultAlertSnapshotRateLimitPerDay {
		t.Fatalf("expected fallback per-day limit, got %d", got)
	}
	if got := resolveAlertMaxTrackedJobs(); got != jobfilter.DefaultMaxTrackedJobs {
		t.Fatalf("expected fallback tracked jobs cap, got %d", got)
	}
}

func newAlertSnapshotGuardTestRedis(t *testing.T) (*miniredis.Miniredis, *redisAlertSnapshotGuard) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, &redisAlertSnapshotGuard{client: client}
}

func TestRedisAlertSnapshotGuardWindows(t *testing.T) {
	server, guard := newAlertSnapshotGuardTestRedis(t)
	ctx := context.Background()

	first, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil || !first.Allowed {
		t.Fatalf("expected first allowed, got %#v err=%v", first, err)
	}
	second, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil || !second.Allowed {
		t.Fatalf("expected second allowed, got %#v err=%v", second, err)
	}
	third, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil {
		t.Fatalf("reserve third: %v", err)
	}
	if third.Allowed || third.RetryAfter <= 0 || third.RetryAfter > time.Minute {
		t.Fatalf("expected per-minute denial, got %#v", third)
	}

	server.FastForward(time.Minute + time.Second)
	afterMinute, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil || !afterMinute.Allowed {
		t.Fatalf("expected reservation after minute window, got %#v err=%v", afterMinute, err)
	}
	dayDenied, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil {
		t.Fatalf("reserve day denied: %v", err)
	}
	if dayDenied.Allowed || dayDenied.RetryAfter <= 0 || dayDenied.RetryAfter > 24*time.Hour {
		t.Fatalf("expected per-day denial, got %#v", dayDenied)
	}

	otherUser, err := guard.Reserve(ctx, "user-b", 2, 3)
	if err != nil || !otherUser.Allowed {
		t.Fatalf("expected independent user budget, got %#v err=%v", otherUser, err)
	}

	for _, key := range []string{
		alertSnapshotKeyPrefix + "minute:user-a",
		alertSnapshotKeyPrefix + "day:user-a",
	} {
		if ttl := server.TTL(key); ttl <= 0 {
			t.Fatalf("expected positive TTL for %s, got %v", key, ttl)
		}
	}

	server.FastForward(24 * time.Hour)
	afterDay, err := guard.Reserve(ctx, "user-a", 2, 3)
	if err != nil || !afterDay.Allowed {
		t.Fatalf("expected day budget reset, got %#v err=%v", afterDay, err)
	}
}
