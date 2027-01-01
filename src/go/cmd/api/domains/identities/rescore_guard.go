package identities

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	defaultPreferenceRescoreCooldownSeconds  = 300
	defaultMaxPreferenceRescoreJobsPerUpdate = 100
	defaultMaxPreferenceRescoreJobsPerHour   = 500
	preferenceRescoreHourWindow              = time.Hour
	preferenceRescoreKeyPrefix               = "coverletter:preference-rescore:"
)

type preferenceRescoreReservation struct {
	Allowed     bool
	AllowedJobs int
	RetryAfter  time.Duration
}

type preferenceRescoreGuard interface {
	Reserve(ctx context.Context, identityID string, requestedJobs int, cooldown time.Duration, hourlyLimit int) (preferenceRescoreReservation, error)
}

type redisPreferenceRescoreGuard struct {
	client *redis.Client
}

var preferenceRescoreGuardFactory = func() preferenceRescoreGuard {
	return &redisPreferenceRescoreGuard{client: defaultRedisClient()}
}

// SetPreferenceRescoreGuardProvider allows tests or wrappers to inject the
// rescore throttle implementation.
func SetPreferenceRescoreGuardProvider(provider func() preferenceRescoreGuard) {
	if provider == nil {
		return
	}
	preferenceRescoreGuardFactory = provider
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

func resolvePreferenceRescoreCooldownSeconds() int {
	return resolvePositiveIntEnv("PREFERENCE_RESCORE_COOLDOWN_SECONDS", defaultPreferenceRescoreCooldownSeconds)
}

func resolveMaxPreferenceRescoreJobsPerUpdate() int {
	return resolvePositiveIntEnv("MAX_PREFERENCE_RESCORE_JOBS_PER_UPDATE", defaultMaxPreferenceRescoreJobsPerUpdate)
}

func resolveMaxPreferenceRescoreJobsPerHour() int {
	return resolvePositiveIntEnv("MAX_PREFERENCE_RESCORE_JOBS_PER_HOUR", defaultMaxPreferenceRescoreJobsPerHour)
}

func reservePreferenceRescore(
	ctx context.Context,
	identityID string,
	requestedJobs int,
	cooldown time.Duration,
	hourlyLimit int,
) (preferenceRescoreReservation, error) {
	return preferenceRescoreGuardFactory().Reserve(ctx, identityID, requestedJobs, cooldown, hourlyLimit)
}

var preferenceRescoreReserveScript = redis.NewScript(`
local cooldownTTL = redis.call('PTTL', KEYS[1])
if cooldownTTL > 0 then
  return {0, cooldownTTL, 0}
end

local limit = tonumber(ARGV[2])
local requested = tonumber(ARGV[3])
local current = tonumber(redis.call('GET', KEYS[2]) or '0')
local remaining = limit - current
if remaining <= 0 then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then
    ttl = tonumber(ARGV[4])
  end
  return {0, ttl, 0}
end

local allowed = requested
if allowed > remaining then
  allowed = remaining
end
if allowed <= 0 then
  return {0, tonumber(ARGV[4]), 0}
end

redis.call('SET', KEYS[1], '1', 'PX', ARGV[1])
local newCount = redis.call('INCRBY', KEYS[2], allowed)
if newCount == allowed then
  redis.call('PEXPIRE', KEYS[2], ARGV[4])
else
  local hourlyTTL = redis.call('PTTL', KEYS[2])
  if hourlyTTL <= 0 then
    redis.call('PEXPIRE', KEYS[2], ARGV[4])
  end
end

return {1, 0, allowed}
`)

func (g *redisPreferenceRescoreGuard) Reserve(
	ctx context.Context,
	identityID string,
	requestedJobs int,
	cooldown time.Duration,
	hourlyLimit int,
) (preferenceRescoreReservation, error) {
	if requestedJobs <= 0 {
		return preferenceRescoreReservation{Allowed: true, AllowedJobs: 0}, nil
	}
	if cooldown <= 0 {
		cooldown = defaultPreferenceRescoreCooldownSeconds * time.Second
	}
	if hourlyLimit <= 0 {
		hourlyLimit = defaultMaxPreferenceRescoreJobsPerHour
	}

	cooldownKey := preferenceRescoreKeyPrefix + "cooldown:" + identityID
	hourlyKey := preferenceRescoreKeyPrefix + "hourly:" + identityID
	raw, err := preferenceRescoreReserveScript.Run(
		ctx,
		g.client,
		[]string{cooldownKey, hourlyKey},
		cooldown.Milliseconds(),
		hourlyLimit,
		requestedJobs,
		preferenceRescoreHourWindow.Milliseconds(),
	).Result()
	if err != nil {
		return preferenceRescoreReservation{}, fmt.Errorf("reserve preference rescore budget: %w", err)
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 3 {
		return preferenceRescoreReservation{}, fmt.Errorf("unexpected rescore reservation response: %T", raw)
	}

	allowed := redisInt64(values[0]) == 1
	retryAfterMs := redisInt64(values[1])
	allowedJobs := int(redisInt64(values[2]))
	return preferenceRescoreReservation{
		Allowed:     allowed,
		AllowedJobs: allowedJobs,
		RetryAfter:  time.Duration(retryAfterMs) * time.Millisecond,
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
