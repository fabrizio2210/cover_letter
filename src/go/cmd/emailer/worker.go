package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/observability"
)

var (
	emailSentCounter       = observability.NewCounter("coverletter_emails_sent_total", "Emails successfully delivered via SMTP.")
	emailFailedCounter     = observability.NewCounter("coverletter_emails_failed_total", "Emails that exhausted delivery attempts.")
	emailRejectedCounter   = observability.NewCounter("coverletter_emails_rejected_total", "Queue messages rejected as invalid envelopes.")
	emailRetryCounter      = observability.NewCounter("coverletter_emails_retry_total", "Email delivery attempts that failed and were retried.")
	emailDurationHistogram = observability.NewHistogram("coverletter_email_delivery_duration_seconds", "SMTP delivery attempt duration in seconds.")
	emailLastSuccessGauge  = observability.NewGauge("coverletter_emailer_last_success_timestamp_seconds", "Unix timestamp of the last successful email delivery.")
	retryBackoff           = []time.Duration{time.Second, 5 * time.Second}
	defaultPollInterval    = 250 * time.Millisecond
	defaultSweepInterval   = time.Minute
)

type Worker struct {
	cfg           Config
	queue         *Queue
	sender        MailSender
	log           *slog.Logger
	budget        EmailBudgetGuard
	pollInterval  time.Duration
	sweepInterval time.Duration
	maxAttempts   int
	retryBackoff  []time.Duration
	sleep         func(ctx context.Context, d time.Duration) error
}

func NewWorker(cfg Config, queue *Queue, sender MailSender, logger *slog.Logger, budget ...EmailBudgetGuard) *Worker {
	var guard EmailBudgetGuard
	if len(budget) > 0 {
		guard = budget[0]
	}
	return &Worker{
		cfg:           cfg,
		queue:         queue,
		sender:        sender,
		log:           logger,
		budget:        guard,
		pollInterval:  defaultPollInterval,
		sweepInterval: defaultSweepInterval,
		maxAttempts:   3,
		retryBackoff:  append([]time.Duration(nil), retryBackoff...),
		sleep:         sleepContext,
	}
}

func budgetBackoff(decision EmailBudgetDecision) time.Duration {
	delay := decision.RetryAfter
	if delay <= 0 {
		delay = time.Second
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	if delay < time.Second {
		delay = time.Second
	}
	return delay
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
		if w.budget != nil {
			decision, budgetErr := w.budget.Check(ctx)
			if budgetErr != nil {
				w.log.Warn("failed to check email send budget; pausing", "error", budgetErr.Error())
				if sleepErr := w.sleep(ctx, w.pollInterval); sleepErr != nil {
					return nil
				}
				continue
			}
			if !decision.Allowed {
				w.log.Warn("email send budget exhausted; pausing",
					"reason", decision.Reason,
					"retry_after", decision.RetryAfter.String(),
				)
				if sleepErr := w.sleep(ctx, budgetBackoff(decision)); sleepErr != nil {
					return nil
				}
				continue
			}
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
		emailRejectedCounter.Inc(map[string]string{"reason": "invalid_envelope"})
		if ackErr := w.queue.Ack(context.Background(), claim); ackErr != nil {
			w.log.Warn("failed to acknowledge rejected envelope", "error", ackErr.Error())
		}
		return
	}

	for attempt := 1; attempt <= w.maxAttempts; attempt++ {
		if w.budget != nil {
			decision, budgetErr := w.budget.Reserve(context.Background())
			if budgetErr != nil || !decision.Allowed {
				reason := decision.Reason
				if budgetErr != nil {
					reason = budgetErr.Error()
				}
				w.log.Warn("email send budget unavailable; requeueing message",
					"id", env.ID,
					"type", env.Type,
					"recipient", maskRecipient(env.To),
					"reason", reason,
				)
				if requeueErr := w.queue.RequeueClaim(context.Background(), claim); requeueErr != nil {
					w.log.Warn("failed to requeue message after send budget denial",
						"id", env.ID,
						"type", env.Type,
						"recipient", maskRecipient(env.To),
						"error", requeueErr.Error(),
					)
				}
				return
			}
		}
		// The delivery attempt is not cancelled by shutdown; it is bounded by the
		// configured per-message SMTP deadline inside the sender.
		attemptStarted := time.Now()
		sendErr := w.sender.Send(context.Background(), env)
		emailDurationHistogram.Observe(map[string]string{"type": env.Type}, time.Since(attemptStarted).Seconds())
		if sendErr == nil {
			emailSentCounter.Inc(map[string]string{"type": env.Type})
			emailLastSuccessGauge.Set(nil, float64(time.Now().Unix()))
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
			emailFailedCounter.Inc(map[string]string{"type": env.Type})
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

		emailRetryCounter.Inc(map[string]string{"type": env.Type})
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
