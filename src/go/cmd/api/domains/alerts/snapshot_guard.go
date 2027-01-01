package alerts

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/redisutil"
	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
	"github.com/go-redis/redis/v8"
)

const (
	defaultAlertSnapshotRateLimitPerMinute = 10
	defaultAlertSnapshotRateLimitPerDay    = 100
	alertSnapshotKeyPrefix                 = "coverletter:alert-snapshot:"
)

type alertSnapshotReservation struct {
	Allowed    bool
	RetryAfter time.Duration
}

type alertSnapshotGuard interface {
	Reserve(ctx context.Context, userID string, perMinute int, perDay int) (alertSnapshotReservation, error)
}

type redisAlertSnapshotGuard struct {
	client *redis.Client
}

var alertSnapshotGuardFactory = func() alertSnapshotGuard {
	return &redisAlertSnapshotGuard{client: redisutil.NewClient()}
}

// SetAlertSnapshotGuardProvider allows tests or wrappers to inject the alert
// snapshot rate-limit implementation.
func SetAlertSnapshotGuardProvider(provider func() alertSnapshotGuard) {
	if provider == nil {
		return
	}
	alertSnapshotGuardFactory = provider
}

func resolveAlertSnapshotRateLimitPerMinute() int {
	return resolvePositiveIntEnv("ALERT_SNAPSHOT_RATE_LIMIT_PER_MINUTE", defaultAlertSnapshotRateLimitPerMinute)
}

func resolveAlertSnapshotRateLimitPerDay() int {
	return resolvePositiveIntEnv("ALERT_SNAPSHOT_RATE_LIMIT_PER_DAY", defaultAlertSnapshotRateLimitPerDay)
}

func resolveAlertMaxTrackedJobs() int {
	return resolvePositiveIntEnv("ALERT_MAX_TRACKED_JOBS", jobfilter.DefaultMaxTrackedJobs)
}

func resolvePositiveIntEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func reserveAlertSnapshot(ctx context.Context, userID string, perMinute int, perDay int) (alertSnapshotReservation, error) {
	return alertSnapshotGuardFactory().Reserve(ctx, userID, perMinute, perDay)
}

var alertSnapshotReserveScript = redis.NewScript(`
local minuteLimit = tonumber(ARGV[1])
local minuteWindow = tonumber(ARGV[2])
local dayLimit = tonumber(ARGV[3])
local dayWindow = tonumber(ARGV[4])

local minuteCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if minuteCount >= minuteLimit then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then
    ttl = minuteWindow
  end
  return {0, ttl}
end

local dayCount = tonumber(redis.call('GET', KEYS[2]) or '0')
if dayCount >= dayLimit then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then
    ttl = dayWindow
  end
  return {0, ttl}
end

local newMinute = redis.call('INCR', KEYS[1])
if newMinute == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], minuteWindow)
end
local newDay = redis.call('INCR', KEYS[2])
if newDay == 1 or redis.call('PTTL', KEYS[2]) <= 0 then
  redis.call('PEXPIRE', KEYS[2], dayWindow)
end

return {1, 0}
`)

func (g *redisAlertSnapshotGuard) Reserve(
	ctx context.Context,
	userID string,
	perMinute int,
	perDay int,
) (alertSnapshotReservation, error) {
	if perMinute <= 0 {
		perMinute = defaultAlertSnapshotRateLimitPerMinute
	}
	if perDay <= 0 {
		perDay = defaultAlertSnapshotRateLimitPerDay
	}

	minuteKey := alertSnapshotKeyPrefix + "minute:" + userID
	dayKey := alertSnapshotKeyPrefix + "day:" + userID
	raw, err := alertSnapshotReserveScript.Run(
		ctx,
		g.client,
		[]string{minuteKey, dayKey},
		perMinute,
		time.Minute.Milliseconds(),
		perDay,
		(24 * time.Hour).Milliseconds(),
	).Result()
	if err != nil {
		return alertSnapshotReservation{}, fmt.Errorf("reserve alert snapshot budget: %w", err)
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return alertSnapshotReservation{}, fmt.Errorf("unexpected alert snapshot reservation response: %T", raw)
	}
	allowed := redisInt64(values[0]) == 1
	retryAfterMs := redisInt64(values[1])
	return alertSnapshotReservation{
		Allowed:    allowed,
		RetryAfter: time.Duration(retryAfterMs) * time.Millisecond,
	}, nil
}

func redisInt64(value interface{}) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case uint64:
		return int64(v)
	case string:
		parsed, _ := strconv.ParseInt(v, 10, 64)
		return parsed
	default:
		return 0
	}
}
