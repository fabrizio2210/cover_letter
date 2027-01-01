package main

import (
	"context"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
)

const emailBudgetKeyPrefix = "coverletter:emailer:budget:"

type EmailBudgetDecision struct {
	Allowed    bool
	Reason     string
	RetryAfter time.Duration
}

type EmailBudgetGuard interface {
	Check(ctx context.Context) (EmailBudgetDecision, error)
	Reserve(ctx context.Context) (EmailBudgetDecision, error)
}

type emailBudgetClient interface {
	Eval(ctx context.Context, script string, keys []string, args ...interface{}) *redis.Cmd
}

type RedisEmailBudget struct {
	client      emailBudgetClient
	hourlyLimit int
	dailyLimit  int
	now         func() time.Time
}

func NewRedisEmailBudget(client *redis.Client, cfg Config) *RedisEmailBudget {
	hourly := cfg.HourlySendBudget
	if hourly <= 0 {
		hourly = 100
	}
	daily := cfg.DailySendBudget
	if daily <= 0 {
		daily = 500
	}
	return &RedisEmailBudget{
		client:      client,
		hourlyLimit: hourly,
		dailyLimit:  daily,
		now:         time.Now,
	}
}

func (b *RedisEmailBudget) windowKeys(now time.Time) (string, string, int64, int64) {
	utcNow := now.UTC()
	hourKey := emailBudgetKeyPrefix + "hour:" + utcNow.Format("2006010215")
	dayKey := emailBudgetKeyPrefix + "day:" + utcNow.Format("20060102")
	nextHour := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), utcNow.Hour(), 0, 0, 0, time.UTC).Add(time.Hour)
	nextDay := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	hourTTL := nextHour.Sub(utcNow).Milliseconds()
	if hourTTL < 1 {
		hourTTL = 1
	}
	dayTTL := nextDay.Sub(utcNow).Milliseconds()
	if dayTTL < 1 {
		dayTTL = 1
	}
	return hourKey, dayKey, hourTTL, dayTTL
}

const emailBudgetCheckScript = `
local hourCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if hourCount >= tonumber(ARGV[1]) then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = tonumber(ARGV[3]) end
  return {0, ttl, 'hourly_budget_exhausted'}
end
local dayCount = tonumber(redis.call('GET', KEYS[2]) or '0')
if dayCount >= tonumber(ARGV[2]) then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then ttl = tonumber(ARGV[4]) end
  return {0, ttl, 'daily_budget_exhausted'}
end
return {1, 0, 'ok'}
`

const emailBudgetReserveScript = `
local hourCount = tonumber(redis.call('GET', KEYS[1]) or '0')
if hourCount >= tonumber(ARGV[1]) then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = tonumber(ARGV[3]) end
  return {0, ttl, 'hourly_budget_exhausted'}
end
local dayCount = tonumber(redis.call('GET', KEYS[2]) or '0')
if dayCount >= tonumber(ARGV[2]) then
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl <= 0 then ttl = tonumber(ARGV[4]) end
  return {0, ttl, 'daily_budget_exhausted'}
end
local newHour = redis.call('INCR', KEYS[1])
if newHour == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
end
local newDay = redis.call('INCR', KEYS[2])
if newDay == 1 or redis.call('PTTL', KEYS[2]) <= 0 then
  redis.call('PEXPIRE', KEYS[2], ARGV[4])
end
return {1, 0, 'ok'}
`

func (b *RedisEmailBudget) evaluate(ctx context.Context, script string) (EmailBudgetDecision, error) {
	hourKey, dayKey, hourTTL, dayTTL := b.windowKeys(b.now())
	raw, err := b.client.Eval(
		ctx,
		script,
		[]string{hourKey, dayKey},
		b.hourlyLimit,
		b.dailyLimit,
		hourTTL,
		dayTTL,
	).Result()
	if err != nil {
		return EmailBudgetDecision{}, err
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 3 {
		return EmailBudgetDecision{}, fmt.Errorf("unexpected email budget response: %T", raw)
	}
	allowed := redisInt64(values[0]) == 1
	reason, _ := values[2].(string)
	if reason == "" {
		if rawBytes, ok := values[2].([]byte); ok {
			reason = string(rawBytes)
		}
	}
	return EmailBudgetDecision{
		Allowed:    allowed,
		Reason:     reason,
		RetryAfter: time.Duration(redisInt64(values[1])) * time.Millisecond,
	}, nil
}

func (b *RedisEmailBudget) Check(ctx context.Context) (EmailBudgetDecision, error) {
	return b.evaluate(ctx, emailBudgetCheckScript)
}

func (b *RedisEmailBudget) Reserve(ctx context.Context) (EmailBudgetDecision, error) {
	return b.evaluate(ctx, emailBudgetReserveScript)
}

func redisInt64(value interface{}) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case uint64:
		return int64(typed)
	case string:
		var parsed int64
		_, _ = fmt.Sscan(typed, &parsed)
		return parsed
	default:
		return 0
	}
}
