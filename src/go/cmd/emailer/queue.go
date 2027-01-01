package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"github.com/go-redis/redis/v8"
)

// Claim is an envelope moved from the main queue into the processing list.
type Claim struct {
	Payload []byte
	Wrapper string
}

type queueBackend interface {
	Claim(ctx context.Context, source, processing string, claimedAt time.Time) (Claim, bool, error)
	Ack(ctx context.Context, processing, wrapper string) error
	Requeue(ctx context.Context, source, processing, wrapper, payload string) error
	Processing(ctx context.Context, processing string) ([]string, error)
}

type processingWrapper struct {
	ClaimedAt time.Time       `json:"claimed_at"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Raw       string          `json:"raw,omitempty"`
}

type Queue struct {
	backend    queueBackend
	source     string
	processing string
	staleAfter time.Duration
	now        func() time.Time
	log        *slog.Logger
}

func NewRedisQueue(client *redis.Client, queueName string, logger *slog.Logger) *Queue {
	return &Queue{
		backend:    &redisQueueBackend{client: client, maxDepth: emailqueue.ResolveMaxQueueDepth()},
		source:     queueName,
		processing: queueName + ":processing",
		staleAfter: 2 * time.Minute,
		now:        time.Now,
		log:        logger,
	}
}

func newQueueWithBackend(backend queueBackend, queueName string, now func() time.Time, logger *slog.Logger) *Queue {
	if now == nil {
		now = time.Now
	}
	return &Queue{
		backend:    backend,
		source:     queueName,
		processing: queueName + ":processing",
		staleAfter: 2 * time.Minute,
		now:        now,
		log:        logger,
	}
}

func (q *Queue) Claim(ctx context.Context) (Claim, bool, error) {
	return q.backend.Claim(ctx, q.source, q.processing, q.now().UTC())
}

func (q *Queue) Ack(ctx context.Context, claim Claim) error {
	return q.backend.Ack(ctx, q.processing, claim.Wrapper)
}

// RequeueClaim returns a claimed message to the tail of the main queue without delivery.
func (q *Queue) RequeueClaim(ctx context.Context, claim Claim) error {
	return q.backend.Requeue(ctx, q.source, q.processing, claim.Wrapper, string(claim.Payload))
}

// RequeueOrphans returns processing entries to the tail of the main queue.
// When all is true, every entry is requeued (used at startup). Otherwise only
// entries older than staleAfter or with malformed wrappers are requeued.
func (q *Queue) RequeueOrphans(ctx context.Context, all bool) (int, error) {
	entries, err := q.backend.Processing(ctx, q.processing)
	if err != nil {
		return 0, err
	}

	requeued := 0
	now := q.now()
	for _, entry := range entries {
		payload, claimedAt, parseErr := decodeProcessingEntry(entry)
		if !all && parseErr == nil && !claimedAt.IsZero() && now.Sub(claimedAt) < q.staleAfter {
			continue
		}

		if err := q.backend.Requeue(ctx, q.source, q.processing, entry, payload); err != nil {
			return requeued, err
		}
		requeued++
	}
	if requeued > 0 && q.log != nil {
		q.log.Info("requeued processing entries", "count", requeued, "all", all)
	}
	return requeued, nil
}

func decodeProcessingEntry(entry string) (string, time.Time, error) {
	var wrapper processingWrapper
	if err := json.Unmarshal([]byte(entry), &wrapper); err != nil {
		return entry, time.Time{}, err
	}
	payload := wrapper.Raw
	if payload == "" && len(wrapper.Payload) > 0 {
		payload = string(wrapper.Payload)
	}
	if payload == "" {
		return entry, wrapper.ClaimedAt, fmt.Errorf("processing wrapper has no payload")
	}
	return payload, wrapper.ClaimedAt, nil
}

type redisQueueBackend struct {
	client   *redis.Client
	maxDepth int
}

// claimScript pops the oldest envelope from the left (producers RPUSH to the
// right), wraps it with a claim timestamp, and pushes it to the processing list.
const claimScript = `
local item = redis.call('LPOP', KEYS[1])
if not item then
  return nil
end
local ok, decoded = pcall(cjson.decode, item)
local wrapper
if ok then
  wrapper = cjson.encode({claimed_at = ARGV[1], payload = decoded})
else
  wrapper = cjson.encode({claimed_at = ARGV[1], raw = item})
end
redis.call('LPUSH', KEYS[2], wrapper)
return {item, wrapper}
`

func (b *redisQueueBackend) Claim(ctx context.Context, source, processing string, claimedAt time.Time) (Claim, bool, error) {
	value, err := b.client.Eval(
		ctx,
		claimScript,
		[]string{source, processing},
		claimedAt.UTC().Format(time.RFC3339Nano),
	).Result()
	if err == redis.Nil || value == nil {
		return Claim{}, false, nil
	}
	if err != nil {
		return Claim{}, false, err
	}
	parts, ok := value.([]interface{})
	if !ok || len(parts) < 2 {
		return Claim{}, false, fmt.Errorf("unexpected claim script result: %T", value)
	}
	payload, ok := parts[0].(string)
	if !ok {
		return Claim{}, false, fmt.Errorf("unexpected claim payload type: %T", parts[0])
	}
	wrapper, ok := parts[1].(string)
	if !ok {
		return Claim{}, false, fmt.Errorf("unexpected claim wrapper type: %T", parts[1])
	}
	return Claim{Payload: []byte(payload), Wrapper: wrapper}, true, nil
}

func (b *redisQueueBackend) Ack(ctx context.Context, processing, wrapper string) error {
	return b.client.LRem(ctx, processing, 1, wrapper).Err()
}

const requeueScript = `
local depth = tonumber(redis.call('LLEN', KEYS[1]) or '0')
if depth >= tonumber(ARGV[3]) then
  return 0
end
redis.call('RPUSH', KEYS[1], ARGV[1])
redis.call('LREM', KEYS[2], 1, ARGV[2])
return 1
`

func (b *redisQueueBackend) Requeue(ctx context.Context, source, processing, wrapper, payload string) error {
	maxDepth := b.maxDepth
	if maxDepth <= 0 {
		maxDepth = emailqueue.DefaultMaxQueueDepth
	}
	raw, err := b.client.Eval(ctx, requeueScript, []string{source, processing}, payload, wrapper, maxDepth).Result()
	if err != nil {
		return err
	}
	if added, ok := raw.(int64); !ok || added != 1 {
		return emailqueue.ErrQueueFull
	}
	return nil
}

func (b *redisQueueBackend) Processing(ctx context.Context, processing string) ([]string, error) {
	return b.client.LRange(ctx, processing, 0, -1).Result()
}
