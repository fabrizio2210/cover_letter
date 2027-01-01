package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/observability"
)

func main() {
	logger := newLogger(os.Stderr)

	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		os.Exit(1)
	}

	client := newRedisClient()
	queueName := cfg.QueueName
	readiness := func() map[string]bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return map[string]bool{"redis": client.Ping(ctx).Err() == nil}
	}
	if err := observability.StartServer(observability.ServerOptions{Service: "emailer", Readiness: readiness}); err != nil {
		logger.Warn("failed to start observability server", "error", err.Error())
	}
	queueDepth := observability.NewGauge("coverletter_queue_depth", "Number of pending messages in a Redis queue.")
	observability.AddCollector(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		for label, key := range map[string]string{"emails_to_send": queueName, "emails_to_send_processing": queueName + ":processing"} {
			if depth, err := client.LLen(ctx, key).Result(); err == nil {
				queueDepth.Set(map[string]string{"queue": label}, float64(depth))
			}
		}
	})
	queue := NewRedisQueue(client, cfg.QueueName, logger)
	sender := NewSMTPSender(cfg)
	budget := NewRedisEmailBudget(client, cfg)
	worker := NewWorker(cfg, queue, sender, logger, budget)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := worker.Run(ctx); err != nil {
		logger.Error("emailer stopped with error", "error", err.Error())
		os.Exit(1)
	}
}
