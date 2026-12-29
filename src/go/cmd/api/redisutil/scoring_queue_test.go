package redisutil

import (
	"context"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
)

type fakeScoringQueueClient struct {
	added   int64
	err     error
	calls   int
	lastKey string
	lastZ   *redis.Z
}

func (f *fakeScoringQueueClient) ZAddNX(_ context.Context, key string, z ...*redis.Z) *redis.IntCmd {
	f.calls++
	f.lastKey = key
	f.lastZ = z[0]
	return redis.NewIntResult(f.added, f.err)
}

func TestCanonicalScoringPayloadSortsKeysAndRemovesWhitespace(t *testing.T) {
	canonical, err := CanonicalScoringPayload([]byte(`{ "user_id": "u1", "job_id": "j1", "identity_id": "i1" }`))
	if err != nil {
		t.Fatalf("canonicalize payload: %v", err)
	}
	want := `{"identity_id":"i1","job_id":"j1","user_id":"u1"}`
	if string(canonical) != want {
		t.Fatalf("expected %s, got %s", want, canonical)
	}
}

func TestEnqueueScoringMessageUsesZAddNXWithMillisecondScore(t *testing.T) {
	client := &fakeScoringQueueClient{added: 1}
	now := time.UnixMilli(1767000000123)

	added, err := enqueueScoringMessageAt(
		context.Background(),
		client,
		"job_scoring_queue",
		[]byte(`{"job_id":"j1","user_id":"u1","identity_id":"i1"}`),
		now,
	)
	if err != nil {
		t.Fatalf("enqueue scoring message: %v", err)
	}
	if !added {
		t.Fatal("expected message to be reported as added")
	}
	if client.calls != 1 {
		t.Fatalf("expected 1 ZAddNX call, got %d", client.calls)
	}
	if client.lastKey != "job_scoring_queue" {
		t.Fatalf("expected queue key job_scoring_queue, got %q", client.lastKey)
	}
	if client.lastZ.Score != float64(now.UnixMilli()) {
		t.Fatalf("expected score %v, got %v", float64(now.UnixMilli()), client.lastZ.Score)
	}
	if client.lastZ.Member != `{"identity_id":"i1","job_id":"j1","user_id":"u1"}` {
		t.Fatalf("unexpected canonical member %q", client.lastZ.Member)
	}
}

func TestEnqueueScoringMessageReportsDuplicate(t *testing.T) {
	client := &fakeScoringQueueClient{added: 0}

	added, err := enqueueScoringMessageAt(
		context.Background(),
		client,
		"job_scoring_queue",
		[]byte(`{"job_id":"j1","user_id":"u1","identity_id":"i1"}`),
		time.UnixMilli(1000),
	)
	if err != nil {
		t.Fatalf("enqueue scoring message: %v", err)
	}
	if added {
		t.Fatal("expected duplicate to report added=false")
	}
}
