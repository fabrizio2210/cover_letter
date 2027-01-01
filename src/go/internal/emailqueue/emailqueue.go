// Package emailqueue defines the Redis-backed email envelope queue shared by
// verification emails and job alert digests.
package emailqueue

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/go-redis/redis/v8"
)

const (
	DefaultEmailQueueName = "emails_to_send"
	DefaultMaxQueueDepth  = 500
)

var ErrQueueFull = errors.New("email queue is full")

type EmailEnvelope struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
}

type Queue interface {
	Enqueue(ctx context.Context, envelope EmailEnvelope) error
}

type RedisQueue struct {
	client    *redis.Client
	queueName string
	maxDepth  int
}

func ResolveMaxQueueDepth() int {
	raw := strings.TrimSpace(os.Getenv("EMAIL_QUEUE_MAX_DEPTH"))
	if raw == "" {
		return DefaultMaxQueueDepth
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return DefaultMaxQueueDepth
	}
	return value
}

func NewRedisQueue(client *redis.Client, queueName string) *RedisQueue {
	return NewRedisQueueWithMaxDepth(client, queueName, ResolveMaxQueueDepth())
}

func NewRedisQueueWithMaxDepth(client *redis.Client, queueName string, maxDepth int) *RedisQueue {
	if strings.TrimSpace(queueName) == "" {
		queueName = DefaultEmailQueueName
	}
	if maxDepth <= 0 {
		maxDepth = DefaultMaxQueueDepth
	}
	return &RedisQueue{client: client, queueName: queueName, maxDepth: maxDepth}
}

var enqueueScript = redis.NewScript(`
local depth = tonumber(redis.call('LLEN', KEYS[1]) or '0')
if depth >= tonumber(ARGV[2]) then
  return 0
end
redis.call('RPUSH', KEYS[1], ARGV[1])
return 1
`)

func (q *RedisQueue) Enqueue(ctx context.Context, envelope EmailEnvelope) error {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	result, err := enqueueScript.Run(ctx, q.client, []string{q.queueName}, string(payload), q.maxDepth).Result()
	if err != nil {
		return err
	}
	if depthCheck, ok := result.(int64); !ok || depthCheck != 1 {
		return ErrQueueFull
	}
	return nil
}
