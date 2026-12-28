package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	logger := newLogger(os.Stderr)

	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		os.Exit(1)
	}

	client := newRedisClient()
	queue := NewRedisQueue(client, cfg.QueueName, logger)
	sender := NewSMTPSender(cfg)
	worker := NewWorker(cfg, queue, sender, logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := worker.Run(ctx); err != nil {
		logger.Error("emailer stopped with error", "error", err.Error())
		os.Exit(1)
	}
}
