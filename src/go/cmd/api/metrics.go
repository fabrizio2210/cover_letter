package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/db"
	"github.com/fabrizio2210/cover_letter/src/go/internal/observability"
	"github.com/go-redis/redis/v8"
)

type queueMetricSpec struct {
	label string
	name  string
	zset  bool
}

func apiQueueSpecs() []queueMetricSpec {
	env := func(key, fallback string) string {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
		return fallback
	}
	return []queueMetricSpec{
		{"crawler_trigger", env("CRAWLER_TRIGGER_QUEUE_NAME", "crawler_trigger_queue"), true},
		{"crawler_ycombinator", env("CRAWLER_YCOMBINATOR_QUEUE_NAME", "crawler_ycombinator_queue"), false},
		{"crawler_hackernews", env("CRAWLER_HACKERNEWS_QUEUE_NAME", "crawler_hackernews_queue"), false},
		{"crawler_ats_job_extraction", env("CRAWLER_ATS_JOB_EXTRACTION_QUEUE_NAME", "crawler_ats_job_extraction_queue"), false},
		{"crawler_levelsfyi", env("CRAWLER_LEVELSFYI_QUEUE_NAME", "crawler_levelsfyi_queue"), false},
		{"crawler_4dayweek", env("CRAWLER_4DAYWEEK_QUEUE_NAME", "crawler_4dayweek_queue"), false},
		{"enrichment_ats_enrichment", env("CRAWLER_ENRICHMENT_ATS_ENRICHMENT_QUEUE_NAME", "enrichment_ats_enrichment_queue"), false},
		{"enrichment_retiring_jobs", env("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME", "enrichment_retiring_jobs_queue"), false},
		{"job_scoring", env("JOB_SCORING_QUEUE_NAME", "job_scoring_queue"), true},
		{"emails_to_send", env("EMAILS_TO_SEND_QUEUE", "emails_to_send"), false},
	}
}

func startAPIObservability(redisClient *redis.Client) {
	readiness := func() map[string]bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		mongoOK := false
		if strings.TrimSpace(os.Getenv("MONGO_HOST")) != "" {
			mongoOK = db.GetDB().Ping(ctx, nil) == nil
		}
		redisOK := redisClient != nil && redisClient.Ping(ctx).Err() == nil
		return map[string]bool{"mongo": mongoOK, "redis": redisOK}
	}
	if err := observability.StartServer(observability.ServerOptions{
		Service:   "api",
		Readiness: readiness,
	}); err != nil {
		log.Printf("failed to start observability server: %v", err)
	}

	queueDepth := observability.NewGauge("coverletter_queue_depth", "Number of pending messages in a Redis queue.")
	queueOldest := observability.NewGauge("coverletter_queue_oldest_age_seconds", "Age in seconds of the oldest pending sorted-set queue message.")
	activeCrawls := observability.NewGauge("coverletter_active_crawls", "Number of active crawl runs tracked in Redis.")
	schedulerOnline := observability.NewGauge("coverletter_scheduler_online", "Whether the crawler scheduler heartbeat key exists.")
	schedulerHeartbeatAge := observability.NewGauge("coverletter_scheduler_heartbeat_age_seconds", "Age in seconds of the crawler scheduler heartbeat.")
	schedulerRunning := observability.NewGauge("coverletter_scheduler_running", "Whether the crawler scheduler reports a tick running.")
	schedulerEffective := observability.NewGauge("coverletter_scheduler_effective_enabled", "Whether scheduled crawling is effectively enabled.")
	schedulerLastEnqueued := observability.NewGauge("coverletter_scheduler_last_tick_enqueued", "Triggers enqueued in the last scheduler tick.")
	schedulerLastErrors := observability.NewGauge("coverletter_scheduler_last_tick_errors", "Errors recorded in the last scheduler tick.")
	dependencyUp := observability.NewGauge("coverletter_dependency_up", "Whether a service dependency is reachable.")

	specs := apiQueueSpecs()
	statusKey := strings.TrimSpace(os.Getenv("CRAWLER_SCHEDULER_STATUS_KEY"))
	if statusKey == "" {
		statusKey = "coverletter:crawler:scheduler:status"
	}
	observability.AddCollector(func() {
		if redisClient == nil {
			dependencyUp.Set(map[string]string{"dependency": "redis"}, 0)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := redisClient.Ping(ctx).Err(); err != nil {
			dependencyUp.Set(map[string]string{"dependency": "redis"}, 0)
			return
		}
		dependencyUp.Set(map[string]string{"dependency": "redis"}, 1)
		for _, spec := range specs {
			labels := map[string]string{"queue": spec.label}
			if spec.zset {
				depth, err := redisClient.ZCard(ctx, spec.name).Result()
				if err == nil {
					queueDepth.Set(labels, float64(depth))
				}
				oldest, err := redisClient.ZRangeWithScores(ctx, spec.name, 0, 0).Result()
				if err == nil {
					age := 0.0
					if len(oldest) > 0 {
						age = time.Since(time.UnixMilli(int64(oldest[0].Score))).Seconds()
						if age < 0 {
							age = 0
						}
					}
					queueOldest.Set(labels, age)
				}
			} else {
				depth, err := redisClient.LLen(ctx, spec.name).Result()
				if err == nil {
					queueDepth.Set(labels, float64(depth))
				}
			}
		}
		if count, err := redisClient.HLen(ctx, "coverletter:crawler:active_runs").Result(); err == nil {
			activeCrawls.Set(nil, float64(count))
		}
		raw, err := redisClient.Get(ctx, statusKey).Result()
		if err != nil || raw == "" {
			schedulerOnline.Set(nil, 0)
			return
		}
		var status struct {
			Running      bool `json:"running"`
			Effective    bool `json:"effective_enabled"`
			HeartbeatAt  *struct {
				Seconds int64 `json:"seconds"`
				Nanos   int64 `json:"nanos"`
			} `json:"heartbeat_at"`
			LastTickSummary map[string]interface{} `json:"last_tick_summary"`
		}
		if err := json.Unmarshal([]byte(raw), &status); err != nil {
			schedulerOnline.Set(nil, 0)
			return
		}
		schedulerOnline.Set(nil, 1)
		value := func(b bool) float64 {
			if b {
				return 1
			}
			return 0
		}
		schedulerRunning.Set(nil, value(status.Running))
		schedulerEffective.Set(nil, value(status.Effective))
		if status.HeartbeatAt != nil {
			age := time.Since(time.Unix(status.HeartbeatAt.Seconds, status.HeartbeatAt.Nanos)).Seconds()
			if age < 0 {
				age = 0
			}
			schedulerHeartbeatAge.Set(nil, age)
		}
		if status.LastTickSummary != nil {
			if v, ok := status.LastTickSummary["enqueued"].(float64); ok {
				schedulerLastEnqueued.Set(nil, v)
			}
			if v, ok := status.LastTickSummary["errors"].(float64); ok {
				schedulerLastErrors.Set(nil, v)
			}
		}
	})
}
