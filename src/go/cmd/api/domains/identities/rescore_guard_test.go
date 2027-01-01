package identities

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
)

func TestPreferenceRescoreEnvResolvers(t *testing.T) {
	t.Setenv("PREFERENCE_RESCORE_COOLDOWN_SECONDS", "")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE", "")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_HOUR", "")
	if got := resolvePreferenceRescoreCooldownSeconds(); got != defaultPreferenceRescoreCooldownSeconds {
		t.Fatalf("unexpected default cooldown: %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerUpdate(); got != defaultMaxPreferenceRescoreJobsPerUpdate {
		t.Fatalf("unexpected default per-update cap: %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerHour(); got != defaultMaxPreferenceRescoreJobsPerHour {
		t.Fatalf("unexpected default hourly cap: %d", got)
	}

	t.Setenv("PREFERENCE_RESCORE_COOLDOWN_SECONDS", "120")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE", "25")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_HOUR", "75")
	if got := resolvePreferenceRescoreCooldownSeconds(); got != 120 {
		t.Fatalf("expected 120, got %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerUpdate(); got != 25 {
		t.Fatalf("expected 25, got %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerHour(); got != 75 {
		t.Fatalf("expected 75, got %d", got)
	}

	t.Setenv("PREFERENCE_RESCORE_COOLDOWN_SECONDS", "0")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE", "-5")
	t.Setenv("MAX_PREFERENCE_RESCORE_JOBS_PER_HOUR", "abc")
	if got := resolvePreferenceRescoreCooldownSeconds(); got != defaultPreferenceRescoreCooldownSeconds {
		t.Fatalf("expected fallback cooldown, got %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerUpdate(); got != defaultMaxPreferenceRescoreJobsPerUpdate {
		t.Fatalf("expected fallback per-update cap, got %d", got)
	}
	if got := resolveMaxPreferenceRescoreJobsPerHour(); got != defaultMaxPreferenceRescoreJobsPerHour {
		t.Fatalf("expected fallback hourly cap, got %d", got)
	}
}

func newRescoreGuardTestRedis(t *testing.T) (*miniredis.Miniredis, *redisPreferenceRescoreGuard) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, &redisPreferenceRescoreGuard{client: client}
}

func TestRedisPreferenceRescoreGuardCooldown(t *testing.T) {
	server, guard := newRescoreGuardTestRedis(t)
	ctx := context.Background()

	first, err := guard.Reserve(ctx, "identity-1", 1, 5*time.Minute, 100)
	if err != nil {
		t.Fatalf("reserve first: %v", err)
	}
	if !first.Allowed || first.AllowedJobs != 1 {
		t.Fatalf("expected first reservation allowed, got %#v", first)
	}

	second, err := guard.Reserve(ctx, "identity-1", 1, 5*time.Minute, 100)
	if err != nil {
		t.Fatalf("reserve second: %v", err)
	}
	if second.Allowed || second.RetryAfter <= 0 || second.RetryAfter > 5*time.Minute {
		t.Fatalf("expected cooldown denial, got %#v", second)
	}

	server.FastForward(5*time.Minute + time.Second)
	third, err := guard.Reserve(ctx, "identity-1", 1, 5*time.Minute, 100)
	if err != nil {
		t.Fatalf("reserve after cooldown: %v", err)
	}
	if !third.Allowed || third.AllowedJobs != 1 {
		t.Fatalf("expected reservation after cooldown, got %#v", third)
	}
}

func TestRedisPreferenceRescoreGuardHourlyCapAndExpiry(t *testing.T) {
	server, guard := newRescoreGuardTestRedis(t)
	ctx := context.Background()
	cooldown := time.Second

	first, err := guard.Reserve(ctx, "identity-2", 4, cooldown, 5)
	if err != nil {
		t.Fatalf("reserve first: %v", err)
	}
	if !first.Allowed || first.AllowedJobs != 4 {
		t.Fatalf("expected 4 jobs allowed, got %#v", first)
	}

	server.FastForward(cooldown + time.Second)
	second, err := guard.Reserve(ctx, "identity-2", 3, cooldown, 5)
	if err != nil {
		t.Fatalf("reserve second: %v", err)
	}
	if !second.Allowed || second.AllowedJobs != 1 {
		t.Fatalf("expected partial remaining budget of 1 job, got %#v", second)
	}

	server.FastForward(cooldown + time.Second)
	third, err := guard.Reserve(ctx, "identity-2", 1, cooldown, 5)
	if err != nil {
		t.Fatalf("reserve third: %v", err)
	}
	if third.Allowed || third.RetryAfter <= 0 || third.RetryAfter > time.Hour {
		t.Fatalf("expected hourly cap denial, got %#v", third)
	}

	server.FastForward(time.Hour + time.Second)
	fourth, err := guard.Reserve(ctx, "identity-2", 2, cooldown, 5)
	if err != nil {
		t.Fatalf("reserve after hour: %v", err)
	}
	if !fourth.Allowed || fourth.AllowedJobs != 2 {
		t.Fatalf("expected hourly budget reset, got %#v", fourth)
	}

	for _, key := range []string{
		preferenceRescoreKeyPrefix + "cooldown:identity-2",
		preferenceRescoreKeyPrefix + "hourly:identity-2",
	} {
		if ttl := server.TTL(key); ttl <= 0 {
			t.Fatalf("expected positive TTL for %s, got %v", key, ttl)
		}
	}
}
