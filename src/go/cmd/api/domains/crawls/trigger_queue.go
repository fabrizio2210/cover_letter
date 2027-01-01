package crawls

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/go-redis/redis/v8"
)

const (
	scheduledScoreOffsetMS              = int64(1_000_000_000_000_000)
	activeRunsKey                       = "coverletter:crawler:active_runs"
	activeIdentityPrefix                = "coverletter:crawler:active_identity:"
	crawlCooldownKeyPrefix              = "coverletter:crawler:cooldown:"
	manualCrawlKeyPrefix                = "coverletter:crawler:manual:"
	defaultManualCrawlRateLimitPerHour  = 3
	defaultManualCrawlRateLimitPerDay   = 10
	defaultMaxQueuedManualCrawlsPerUser = 2
	defaultTriggerQueueMaxDepth         = 500
)

const enqueueOrPromoteLua = `
local existing = redis.call('ZSCORE', KEYS[1], ARGV[1])
if existing and tonumber(existing) < tonumber(ARGV[4]) then
  local payload = redis.call('HGET', KEYS[2], ARGV[1])
  local run_id = ''
  if payload then
    local ok, decoded = pcall(cjson.decode, payload)
    if ok and decoded then run_id = tostring(decoded.run_id or '') end
  end
  return {'manual_duplicate', run_id, 0}
end

local cooldownTTL = redis.call('PTTL', KEYS[5])
if cooldownTTL > 0 then
  return {'cooldown', '', cooldownTTL}
end

local queueSize = tonumber(redis.call('ZCARD', KEYS[1]) or '0')
if not existing and queueSize >= tonumber(ARGV[7]) then
  return {'queue_full', '', 60000}
end

local queuedForUser = 0
local entries = redis.call('ZRANGE', KEYS[1], 0, -1, 'WITHSCORES')
for i = 1, #entries, 2 do
  local member = entries[i]
  local score = tonumber(entries[i + 1])
  if score and score < tonumber(ARGV[4]) then
    local payload = redis.call('HGET', KEYS[2], member)
    if payload then
      local ok, decoded = pcall(cjson.decode, payload)
      if ok and decoded and tostring(decoded.user_id or '') == ARGV[6] then
        queuedForUser = queuedForUser + 1
      end
    end
  end
end
if queuedForUser >= tonumber(ARGV[8]) then
  return {'queued_limit', '', 60000}
end

local hourCount = tonumber(redis.call('GET', KEYS[3]) or '0')
if hourCount >= tonumber(ARGV[9]) then
  local ttl = redis.call('PTTL', KEYS[3])
  if ttl <= 0 then ttl = tonumber(ARGV[11]) end
  return {'rate_hour', '', ttl}
end
local dayCount = tonumber(redis.call('GET', KEYS[4]) or '0')
if dayCount >= tonumber(ARGV[10]) then
  local ttl = redis.call('PTTL', KEYS[4])
  if ttl <= 0 then ttl = tonumber(ARGV[12]) end
  return {'rate_day', '', ttl}
end

if not existing then
  redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
else
  redis.call('ZADD', KEYS[1], 'XX', ARGV[2], ARGV[1])
  local payload = redis.call('HGET', KEYS[2], ARGV[1])
  if payload then
    local ok, decoded = pcall(cjson.decode, payload)
    if ok and decoded then
      decoded.trigger_source = ARGV[5]
      redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(decoded))
    else
      redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
    end
  else
    redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
  end
end

local newHour = redis.call('INCR', KEYS[3])
if newHour == 1 or redis.call('PTTL', KEYS[3]) <= 0 then
  redis.call('PEXPIRE', KEYS[3], ARGV[11])
end
local newDay = redis.call('INCR', KEYS[4])
if newDay == 1 or redis.call('PTTL', KEYS[4]) <= 0 then
  redis.call('PEXPIRE', KEYS[4], ARGV[12])
end

if not existing then
  return {'added', '', 0}
end
local payload = redis.call('HGET', KEYS[2], ARGV[1])
local run_id = ''
if payload then
  local ok, decoded = pcall(cjson.decode, payload)
  if ok and decoded then run_id = tostring(decoded.run_id or '') end
end
return {'promoted', run_id, 0}
`

type triggerEnqueueOutcome struct {
	Outcome    string
	RunID      string
	RetryAfter time.Duration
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

func resolveManualCrawlRateLimitPerHour() int {
	return resolvePositiveIntEnv("CRAWLER_MANUAL_RATE_LIMIT_PER_HOUR", defaultManualCrawlRateLimitPerHour)
}

func resolveManualCrawlRateLimitPerDay() int {
	return resolvePositiveIntEnv("CRAWLER_MANUAL_RATE_LIMIT_PER_DAY", defaultManualCrawlRateLimitPerDay)
}

func resolveMaxQueuedManualCrawlsPerUser() int {
	return resolvePositiveIntEnv("CRAWLER_MAX_QUEUED_MANUAL_CRAWLS", defaultMaxQueuedManualCrawlsPerUser)
}

func resolveTriggerQueueMaxDepth() int {
	return resolvePositiveIntEnv("CRAWLER_TRIGGER_QUEUE_MAX_DEPTH", defaultTriggerQueueMaxDepth)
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

var triggerEnqueue = defaultTriggerEnqueue

func SetTriggerEnqueueProvider(provider func(ctx context.Context, queueName string, payload *models.CrawlTriggerQueuePayload) (triggerEnqueueOutcome, error)) {
	if provider == nil {
		return
	}
	triggerEnqueue = provider
}

func triggerQueueName() string {
	name := os.Getenv("CRAWLER_TRIGGER_QUEUE_NAME")
	if name == "" {
		name = defaultCrawlerTriggerQueue
	}
	return name
}

func canonicalQueueMember(identityID, userID string) string {
	raw, _ := json.Marshal(struct {
		IdentityID string `json:"identity_id"`
		UserID     string `json:"user_id"`
	}{IdentityID: identityID, UserID: userID})
	return string(raw)
}

func pruneStaleActiveRuns(ctx context.Context, client *redis.Client) {
	entries, err := client.HGetAll(ctx, activeRunsKey).Result()
	if err != nil || len(entries) == 0 {
		return
	}
	for runID, raw := range entries {
		var record struct {
			IdentityID string `json:"identity_id"`
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil || record.IdentityID == "" {
			client.HDel(ctx, activeRunsKey, runID)
			continue
		}
		workflowKey := "coverletter:crawler:active_run:" + runID + ":workflows"
		if client.Exists(ctx, workflowKey).Val() == 0 {
			client.HDel(ctx, activeRunsKey, runID)
			continue
		}
		owner, err := client.Get(ctx, activeIdentityPrefix+record.IdentityID).Result()
		if errors.Is(err, redis.Nil) || (err == nil && owner != runID) {
			client.HDel(ctx, activeRunsKey, runID)
		}
	}
}

func defaultTriggerEnqueue(ctx context.Context, queueName string, payload *models.CrawlTriggerQueuePayload) (triggerEnqueueOutcome, error) {
	client := defaultRedisClient()
	if client == nil {
		payloadBytes, err := json.Marshal(payload)
		if err != nil {
			return triggerEnqueueOutcome{}, err
		}
		if err := queuePush(ctx, queueName, payloadBytes); err != nil {
			return triggerEnqueueOutcome{}, err
		}
		return triggerEnqueueOutcome{Outcome: "added", RunID: payload.GetRunId()}, nil
	}

	pruneStaleActiveRuns(ctx, client)
	if activeRunID, err := client.Get(ctx, activeIdentityPrefix+payload.GetIdentityId()).Result(); err == nil && activeRunID != "" {
		return triggerEnqueueOutcome{Outcome: "active", RunID: activeRunID}, nil
	} else if err != nil && !errors.Is(err, redis.Nil) {
		return triggerEnqueueOutcome{}, err
	}

	member := canonicalQueueMember(payload.GetIdentityId(), payload.GetUserId())
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return triggerEnqueueOutcome{}, err
	}
	score := time.Now().UnixMilli()
	hourKey := manualCrawlKeyPrefix + "hour:" + payload.GetUserId()
	dayKey := manualCrawlKeyPrefix + "day:" + payload.GetUserId()
	cooldownKey := crawlCooldownKeyPrefix + payload.GetIdentityId()
	result, err := client.Eval(
		ctx,
		enqueueOrPromoteLua,
		[]string{queueName, queueName + ":meta", hourKey, dayKey, cooldownKey},
		member,
		score,
		string(payloadBytes),
		scheduledScoreOffsetMS,
		"manual",
		payload.GetUserId(),
		resolveTriggerQueueMaxDepth(),
		resolveMaxQueuedManualCrawlsPerUser(),
		resolveManualCrawlRateLimitPerHour(),
		resolveManualCrawlRateLimitPerDay(),
		time.Hour.Milliseconds(),
		(24 * time.Hour).Milliseconds(),
	).Result()
	if err != nil {
		return triggerEnqueueOutcome{}, err
	}
	values, ok := result.([]interface{})
	if !ok || len(values) == 0 {
		return triggerEnqueueOutcome{}, errors.New("unexpected trigger queue response")
	}
	outcome := redisString(values[0])
	runID := ""
	retryAfterMs := int64(0)
	if len(values) > 1 {
		runID = redisString(values[1])
	}
	if len(values) > 2 {
		retryAfterMs = redisInt64(values[2])
	}
	if runID == "" && outcome != "added" && outcome != "cooldown" && outcome != "queued_limit" && outcome != "rate_hour" && outcome != "rate_day" && outcome != "queue_full" {
		runID = payload.GetRunId()
	}
	return triggerEnqueueOutcome{
		Outcome:    outcome,
		RunID:      runID,
		RetryAfter: time.Duration(retryAfterMs) * time.Millisecond,
	}, nil
}

func redisString(value interface{}) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	default:
		return ""
	}
}
