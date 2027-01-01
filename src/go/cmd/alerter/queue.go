package main

import (
	"context"
	"time"

	common "github.com/fabrizio2210/cover_letter/src/go/internal/proto/common"
	"github.com/fabrizio2210/cover_letter/src/go/internal/retirementqueue"
	"github.com/go-redis/redis/v8"
	"google.golang.org/protobuf/encoding/protojson"
)

type RedisRetirementPublisher struct {
	client    *redis.Client
	queueName string
	cooldown  time.Duration
}

func NewRedisRetirementPublisher(client *redis.Client, queueName string, cooldown time.Duration) *RedisRetirementPublisher {
	if cooldown <= 0 {
		cooldown = retirementqueue.DefaultCooldownDuration
	}
	return &RedisRetirementPublisher{client: client, queueName: queueName, cooldown: cooldown}
}

func (p *RedisRetirementPublisher) Publish(ctx context.Context, event *common.JobRetireEvent) error {
	payload, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(event)
	if err != nil {
		return err
	}
	_, err = retirementqueue.Enqueue(ctx, p.client, p.queueName, event.GetJobId(), []byte(payload), p.cooldown)
	return err
}
