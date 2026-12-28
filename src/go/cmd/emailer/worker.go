package main

import (
	"context"
	"log/slog"
	"time"
)

var (
	retryBackoff         = []time.Duration{time.Second, 5 * time.Second}
	defaultPollInterval  = 250 * time.Millisecond
	defaultSweepInterval = time.Minute
)

type Worker struct {
	cfg           Config
	queue         *Queue
	sender        MailSender
	log           *slog.Logger
	pollInterval  time.Duration
	sweepInterval time.Duration
	maxAttempts   int
	retryBackoff  []time.Duration
	sleep         func(ctx context.Context, d time.Duration) error
}

func NewWorker(cfg Config, queue *Queue, sender MailSender, logger *slog.Logger) *Worker {
	return &Worker{
		cfg:           cfg,
		queue:         queue,
		sender:        sender,
		log:           logger,
		pollInterval:  defaultPollInterval,
		sweepInterval: defaultSweepInterval,
		maxAttempts:   3,
		retryBackoff:  append([]time.Duration(nil), retryBackoff...),
		sleep:         sleepContext,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Run consumes messages until ctx is cancelled or a fatal queue error occurs.
// Redis connection errors are logged and retried rather than terminating the worker.
func (w *Worker) Run(ctx context.Context) error {
	// Requeue any in-flight entries left by a previous process before consuming.
	if _, err := w.queue.RequeueOrphans(ctx, true); err != nil && ctx.Err() == nil {
		w.log.Warn("failed to recover processing entries", "error", err.Error())
	}

	sweepDone := make(chan struct{})
	go func() {
		defer close(sweepDone)
		w.sweepLoop(ctx)
	}()
	defer func() { <-sweepDone }()

	failures := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		claim, ok, err := w.queue.Claim(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			failures++
			w.log.Warn("failed to claim email", "error", err.Error())
			if sleepErr := w.sleep(ctx, w.pollInterval); sleepErr != nil {
				return nil
			}
			continue
		}
		if !ok {
			failures = 0
			if sleepErr := w.sleep(ctx, w.pollInterval); sleepErr != nil {
				return nil
			}
			continue
		}
		failures = 0
		w.process(ctx, claim)
	}
}

func (w *Worker) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(w.sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := w.queue.RequeueOrphans(ctx, false); err != nil && ctx.Err() == nil {
				w.log.Warn("failed to sweep stale processing entries", "error", err.Error())
			}
		}
	}
}

func (w *Worker) process(shutdownCtx context.Context, claim Claim) {
	env, err := ParseEnvelope(claim.Payload)
	if err != nil {
		w.log.Warn("envelope rejected",
			"outcome", "rejected",
			"error", err.Error(),
		)
		if ackErr := w.queue.Ack(context.Background(), claim); ackErr != nil {
			w.log.Warn("failed to acknowledge rejected envelope", "error", ackErr.Error())
		}
		return
	}

	for attempt := 1; attempt <= w.maxAttempts; attempt++ {
		// The delivery attempt is not cancelled by shutdown; it is bounded by the
		// configured per-message SMTP deadline inside the sender.
		sendErr := w.sender.Send(context.Background(), env)
		if sendErr == nil {
			if ackErr := w.queue.Ack(context.Background(), claim); ackErr != nil {
				w.log.Warn("sent email but failed to acknowledge",
					"id", env.ID,
					"type", env.Type,
					"recipient", maskRecipient(env.To),
					"outcome", "ack_failed",
					"error", ackErr.Error(),
				)
				return
			}
			w.log.Info("email sent",
				"id", env.ID,
				"type", env.Type,
				"recipient", maskRecipient(env.To),
				"attempt", attempt,
				"max_attempts", w.maxAttempts,
				"outcome", "sent",
			)
			return
		}

		if attempt == w.maxAttempts {
			w.log.Error("email delivery failed after all attempts",
				"id", env.ID,
				"type", env.Type,
				"recipient", maskRecipient(env.To),
				"attempt", attempt,
				"max_attempts", w.maxAttempts,
				"outcome", "failed",
				"error", redactError(sendErr, env),
			)
			if ackErr := w.queue.Ack(context.Background(), claim); ackErr != nil {
				w.log.Warn("failed to acknowledge exhausted email",
					"id", env.ID,
					"type", env.Type,
					"recipient", maskRecipient(env.To),
					"error", ackErr.Error(),
				)
			}
			return
		}

		w.log.Warn("email delivery attempt failed; retrying",
			"id", env.ID,
			"type", env.Type,
			"recipient", maskRecipient(env.To),
			"attempt", attempt,
			"max_attempts", w.maxAttempts,
			"outcome", "retrying",
			"error", redactError(sendErr, env),
		)
		delay := w.retryBackoff[min(attempt-1, len(w.retryBackoff)-1)]
		if sleepErr := w.sleep(shutdownCtx, delay); sleepErr != nil {
			// Leave the entry in the processing list so startup recovery can redeliver it.
			w.log.Info("shutdown requested during retry backoff; leaving message for recovery",
				"id", env.ID,
				"type", env.Type,
				"recipient", maskRecipient(env.To),
			)
			return
		}
	}
}
