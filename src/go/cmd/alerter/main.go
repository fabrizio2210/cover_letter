package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func main() {
	os.Exit(run())
}

func run() int {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	once := flag.Bool("once", false, "evaluate due alerts once and exit")
	flag.Parse()

	cfg, err := LoadConfig(os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	mongoClient, err := mongo.Connect(connectCtx, options.Client().ApplyURI(cfg.MongoURI))
	if err != nil {
		logger.Error("failed to connect to mongo", "error", err.Error())
		return 1
	}
	defer func() {
		disconnectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mongoClient.Disconnect(disconnectCtx)
	}()
	if err := mongoClient.Ping(connectCtx, nil); err != nil {
		logger.Error("failed to ping mongo", "error", err.Error())
		return 1
	}

	redisClient := newRedisClient(cfg)
	defer redisClient.Close()
	if err := redisClient.Ping(connectCtx).Err(); err != nil {
		logger.Error("failed to ping redis", "error", err.Error())
		return 1
	}

	repo := NewMongoRepository(mongoClient)
	emailQueue := emailqueue.NewRedisQueue(redisClient, cfg.EmailQueueName)
	retirements := NewRedisRetirementPublisher(redisClient, cfg.RetirementQueueName)
	worker := NewWorker(cfg, repo, emailQueue, retirements, logger)

	if *once {
		if err := worker.RunOnce(ctx); err != nil {
			logger.Error("alert evaluation failed", "error", err.Error())
			return 1
		}
		return 0
	}
	if err := worker.Run(ctx); err != nil {
		logger.Error("alerter stopped with error", "error", err.Error())
		return 1
	}
	logger.Info("alerter stopped")
	return 0
}
