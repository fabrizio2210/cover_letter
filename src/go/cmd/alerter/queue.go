package main

import (
	"context"

	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"github.com/go-redis/redis/v8"
	"google.golang.org/protobuf/encoding/protojson"
)

type RedisRetirementPublisher struct {
	client    *redis.Client
	queueName string
}

func NewRedisRetirementPublisher(client *redis.Client, queueName string) *RedisRetirementPublisher {
	return &RedisRetirementPublisher{client: client, queueName: queueName}
}

func (p *RedisRetirementPublisher) Publish(ctx context.Context, event *common.JobRetireEvent) error {
	payload, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(event)
	if err != nil {
		return err
	}
	return p.client.RPush(ctx, p.queueName, string(payload)).Err()
}
