package retirementqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	CooldownKeyPrefix       = "coverletter:retirement-check:cooldown:"
	DefaultCooldownDuration = time.Hour
)

type Result struct {
	Enqueued   bool
	RetryAfter time.Duration
}

var enqueueLua = redis.NewScript(`
local ttl = redis.call('PTTL', KEYS[2])
if ttl > 0 then
  return {0, ttl}
end
redis.call('RPUSH', KEYS[1], ARGV[1])
redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
return {1, 0}
`)

func CooldownKey(jobID string) string {
	return CooldownKeyPrefix + jobID
}

func Enqueue(
	ctx context.Context,
	client *redis.Client,
	queueName string,
	jobID string,
	payload []byte,
	cooldown time.Duration,
) (Result, error) {
	if client == nil {
		return Result{}, errors.New("redis client is required")
	}
	if jobID == "" {
		return Result{}, errors.New("job_id is required")
	}
	if cooldown <= 0 {
		cooldown = DefaultCooldownDuration
	}
	raw, err := enqueueLua.Run(
		ctx,
		client,
		[]string{queueName, CooldownKey(jobID)},
		string(payload),
		cooldown.Milliseconds(),
	).Result()
	if err != nil {
		return Result{}, err
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return Result{}, errors.New("unexpected retirement queue response")
	}
	return Result{
		Enqueued:   redisInt64(values[0]) == 1,
		RetryAfter: time.Duration(redisInt64(values[1])) * time.Millisecond,
	}, nil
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
		if _, err := fmt.Sscan(typed, &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}
