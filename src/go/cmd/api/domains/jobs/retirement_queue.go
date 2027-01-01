package jobs

import (
	"context"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/retirementqueue"
)

var retirementCheckEnqueue = func(
	ctx context.Context,
	queueName string,
	jobID string,
	payload []byte,
	cooldown time.Duration,
) (retirementqueue.Result, error) {
	return retirementqueue.Enqueue(ctx, defaultRedisClient(), queueName, jobID, payload, cooldown)
}

func SetRetirementCheckQueueProvider(provider func(context.Context, string, string, []byte, time.Duration) (retirementqueue.Result, error)) {
	if provider == nil {
		return
	}
	retirementCheckEnqueue = provider
}
