package jobs

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	defaultScoringRateLimitPerHour         = 20
	defaultScoringRateLimitPerDay          = 100
	defaultRetirementCheckRateLimitPerHour = 15
	defaultRetirementCheckCooldownSeconds  = 3600
	scoringRateKeyPrefix                   = "coverletter:job-scoring:rate:"
	retirementCheckRateKeyPrefix           = "coverletter:retirement-check:rate:"
)

type jobActionReservation struct {
	Allowed    bool
	RetryAfter time.Duration
}

type jobRateGuard interface {
	Reserve(ctx context.Context, keyPrefix, userID string, perHour int, perDay int) (jobActionReservation, error)
}

type redisJobRateGuard struct {
	client *redis.Client
}

var jobRateGuardFactory = func() jobRateGuard {
	return &redisJobRateGuard{client: defaultRedisClient()}
}

func SetJobRateGuardProvider(provider func() jobRateGuard) {
	if provider == nil {
		return
	}
	jobRateGuardFactory = provider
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

func resolveScoringRateLimitPerHour() int {
	return resolvePositiveIntEnv("SCORING_RATE_LIMIT_PER_HOUR", defaultScoringRateLimitPerHour)
}

func resolveScoringRateLimitPerDay() int {
	return resolvePositiveIntEnv("SCORING_RATE_LIMIT_PER_DAY", defaultScoringRateLimitPerDay)
}

func resolveRetirementCheckRateLimitPerHour() int {
	return resolvePositiveIntEnv("RETIREMENT_CHECK_RATE_LIMIT_PER_HOUR", defaultRetirementCheckRateLimitPerHour)
}

func resolveRetirementCheckCooldownSeconds() int {
	return resolvePositiveIntEnv("RETIREMENT_CHECK_COOLDOWN_SECONDS", defaultRetirementCheckCooldownSeconds)
}

func reserveJobAction(ctx context.Context, keyPrefix, userID string, perHour int, perDay int) (jobActionReservation, error) {
	return jobRateGuardFactory().Reserve(ctx, keyPrefix, userID, perHour, perDay)
}

var jobActionRateLimitScript = redis.NewScript(`
local hourLimit = tonumber(ARGV[1])
local hourWindow = tonumber(ARGV[2])
local dayLimit = tonumber(ARGV[3])
local dayWindow = tonumber(ARGV[4])

local hourCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if hourCount >= hourLimit then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = hourWindow end
  return {0, ttl}
end

if dayLimit > 0 then
  local dayCount = tonumber(redis.call('GET', KEYS[2]) or '0')
  if dayCount >= dayLimit then
    local ttl = redis.call('PTTL', KEYS[2])
    if ttl <= 0 then ttl = dayWindow end
    return {0, ttl}
  end
end

local newHour = redis.call('INCR', KEYS[1])
if newHour == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], hourWindow)
end

if dayLimit > 0 then
  local newDay = redis.call('INCR', KEYS[2])
  if newDay == 1 or redis.call('PTTL', KEYS[2]) <= 0 then
    redis.call('PEXPIRE', KEYS[2], dayWindow)
  end
end

return {1, 0}
`)

func (g *redisJobRateGuard) Reserve(
	ctx context.Context,
	keyPrefix string,
	userID string,
	perHour int,
	perDay int,
) (jobActionReservation, error) {
	if perHour <= 0 {
		perHour = defaultScoringRateLimitPerHour
	}
	hourKey := keyPrefix + "hour:" + userID
	dayKey := keyPrefix + "day:" + userID
	raw, err := jobActionRateLimitScript.Run(
		ctx,
		g.client,
		[]string{hourKey, dayKey},
		perHour,
		time.Hour.Milliseconds(),
		perDay,
		(24 * time.Hour).Milliseconds(),
	).Result()
	if err != nil {
		return jobActionReservation{}, fmt.Errorf("reserve job action budget: %w", err)
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return jobActionReservation{}, fmt.Errorf("unexpected job action reservation response: %T", raw)
	}
	allowed := redisInt64(values[0]) == 1
	retryAfterMs := redisInt64(values[1])
	return jobActionReservation{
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

func respondJobRateLimited(c *gin.Context, message string, retryAfter time.Duration) {
	seconds := int((retryAfter + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	c.Header("Retry-After", strconv.Itoa(seconds))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":               message,
		"retry_after_seconds": seconds,
	})
}

func resolveRetirementCheckCooldown() time.Duration {
	return time.Duration(resolveRetirementCheckCooldownSeconds()) * time.Second
}
