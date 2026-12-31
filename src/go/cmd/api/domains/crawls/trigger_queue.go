package crawls

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/go-redis/redis/v8"
)

const (
	scheduledScoreOffsetMS = int64(1_000_000_000_000_000)
	activeRunsKey          = "coverletter:crawler:active_runs"
	activeIdentityPrefix   = "coverletter:crawler:active_identity:"
)

const enqueueOrPromoteLua = `
local existing = redis.call('ZSCORE', KEYS[1], ARGV[1])
if not existing then
  redis.call('ZADD', KEYS[1], ARGV[2], ARGV[1])
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
  return {'added', ''}
end
if tonumber(existing) < tonumber(ARGV[4]) then
  local payload = redis.call('HGET', KEYS[2], ARGV[1])
  local run_id = ''
  if payload then
    local ok, decoded = pcall(cjson.decode, payload)
    if ok and decoded then run_id = tostring(decoded.run_id or '') end
  end
  return {'manual_duplicate', run_id}
end
redis.call('ZADD', KEYS[1], 'XX', ARGV[2], ARGV[1])
local payload = redis.call('HGET', KEYS[2], ARGV[1])
local run_id = ''
if payload then
  local ok, decoded = pcall(cjson.decode, payload)
  if ok and decoded then
    run_id = tostring(decoded.run_id or '')
    decoded.trigger_source = ARGV[5]
    redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(decoded))
  end
else
  redis.call('HSET', KEYS[2], ARGV[1], ARGV[3])
end
return {'promoted', run_id}
`

type triggerEnqueueOutcome struct {
	Outcome string
	RunID   string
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
	result, err := client.Eval(
		ctx,
		enqueueOrPromoteLua,
		[]string{queueName, queueName + ":meta"},
		member,
		score,
		string(payloadBytes),
		scheduledScoreOffsetMS,
		"manual",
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
	if len(values) > 1 {
		runID = redisString(values[1])
	}
	if runID == "" && outcome != "added" {
		runID = payload.GetRunId()
	}
	return triggerEnqueueOutcome{Outcome: outcome, RunID: runID}, nil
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
