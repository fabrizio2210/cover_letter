// Package emailqueue defines the Redis-backed email envelope queue shared by
// verification emails and job alert digests.
package emailqueue

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/go-redis/redis/v8"
)

const DefaultEmailQueueName = "emails_to_send"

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
}

func NewRedisQueue(client *redis.Client, queueName string) *RedisQueue {
	if strings.TrimSpace(queueName) == "" {
		queueName = DefaultEmailQueueName
	}
	return &RedisQueue{client: client, queueName: queueName}
}

func (q *RedisQueue) Enqueue(ctx context.Context, envelope EmailEnvelope) error {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return q.client.RPush(ctx, q.queueName, payload).Err()
}
