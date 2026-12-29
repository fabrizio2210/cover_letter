package redisutil

import (
	"context"
	"encoding/json"
	"time"

	"github.com/go-redis/redis/v8"
)

type scoringQueueClient interface {
	ZAddNX(ctx context.Context, key string, z ...*redis.Z) *redis.IntCmd
}

// CanonicalScoringPayload returns compact JSON with lexicographically sorted
// keys so all producers use the same sorted-set member for equivalent messages.
func CanonicalScoringPayload(payload []byte) ([]byte, error) {
	var decoded map[string]interface{}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

// EnqueueScoringMessage adds a scoring request to a Redis sorted-set queue
// unless an identical message is already waiting. It returns true when added
// and false when the message was a duplicate.
func EnqueueScoringMessage(ctx context.Context, client *redis.Client, queueName string, payload []byte) (bool, error) {
	return enqueueScoringMessageAt(ctx, client, queueName, payload, time.Now())
}

func enqueueScoringMessageAt(
	ctx context.Context,
	client scoringQueueClient,
	queueName string,
	payload []byte,
	now time.Time,
) (bool, error) {
	canonical, err := CanonicalScoringPayload(payload)
	if err != nil {
		return false, err
	}
	added, err := client.ZAddNX(ctx, queueName, &redis.Z{
		Score:  float64(now.UnixMilli()),
		Member: string(canonical),
	}).Result()
	if err != nil {
		return false, err
	}
	return added > 0, nil
}
