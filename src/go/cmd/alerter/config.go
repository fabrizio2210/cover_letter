package main

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/internal/jobfilter"
)

type Config struct {
	MongoURI                       string
	RedisHost                      string
	RedisPort                      string
	RedisSentinels                 string
	RedisMasterName                string
	EmailQueueName                 string
	RetirementQueueName            string
	RetirementCheckCooldownSeconds int
	AppBaseURL                     string
	PollInterval                   time.Duration
	DigestHourUTC                  int
	WeeklyDayUTC                   int
	MaxEmailItems                  int
	MaxTrackedJobs                 int
	EnqueueRetirementChecks        bool
}

func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		MongoURI:                       strings.TrimSpace(getenv("MONGO_HOST")),
		RedisHost:                      strings.TrimSpace(getenv("REDIS_HOST")),
		RedisPort:                      strings.TrimSpace(getenv("REDIS_PORT")),
		RedisSentinels:                 strings.TrimSpace(getenv("REDIS_SENTINELS")),
		RedisMasterName:                strings.TrimSpace(getenv("REDIS_MASTER_NAME")),
		EmailQueueName:                 strings.TrimSpace(getenv("EMAILS_TO_SEND_QUEUE")),
		RetirementQueueName:            strings.TrimSpace(getenv("CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME")),
		RetirementCheckCooldownSeconds: 3600,
		AppBaseURL:                     strings.TrimRight(strings.TrimSpace(getenv("APP_BASE_URL")), "/"),
		PollInterval:                   5 * time.Minute,
		DigestHourUTC:                  8,
		WeeklyDayUTC:                   1,
		MaxEmailItems:                  25,
		MaxTrackedJobs:                 jobfilter.DefaultMaxTrackedJobs,
		EnqueueRetirementChecks:        true,
	}

	if cfg.MongoURI == "" {
		return Config{}, errors.New("MONGO_HOST is required")
	}
	if cfg.RedisHost == "" {
		cfg.RedisHost = "localhost"
	}
	if cfg.RedisPort == "" {
		cfg.RedisPort = "6379"
	}
	if len(parseSentinels(cfg.RedisSentinels)) > 0 && cfg.RedisMasterName == "" {
		return Config{}, errors.New("REDIS_MASTER_NAME is required when REDIS_SENTINELS is set")
	}
	if cfg.EmailQueueName == "" {
		cfg.EmailQueueName = "emails_to_send"
	}
	if cfg.RetirementQueueName == "" {
		cfg.RetirementQueueName = "enrichment_retiring_jobs_queue"
	}
	if cfg.AppBaseURL == "" {
		return Config{}, errors.New("APP_BASE_URL is required")
	}
	parsedURL, err := url.Parse(cfg.AppBaseURL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
		return Config{}, errors.New("APP_BASE_URL must be an absolute http(s) URL")
	}

	if raw := strings.TrimSpace(getenv("ALERT_POLL_INTERVAL")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 {
			return Config{}, errors.New("ALERT_POLL_INTERVAL must be a positive duration")
		}
		cfg.PollInterval = parsed
	}
	if raw := strings.TrimSpace(getenv("ALERT_DIGEST_HOUR_UTC")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > 23 {
			return Config{}, errors.New("ALERT_DIGEST_HOUR_UTC must be 0-23")
		}
		cfg.DigestHourUTC = parsed
	}
	if raw := strings.TrimSpace(getenv("ALERT_WEEKLY_DAY_UTC")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 || parsed > 6 {
			return Config{}, errors.New("ALERT_WEEKLY_DAY_UTC must be 0-6")
		}
		cfg.WeeklyDayUTC = parsed
	}
	if raw := strings.TrimSpace(getenv("ALERT_MAX_EMAIL_ITEMS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, errors.New("ALERT_MAX_EMAIL_ITEMS must be positive")
		}
		cfg.MaxEmailItems = parsed
	}
	if raw := strings.TrimSpace(getenv("ALERT_MAX_TRACKED_JOBS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, errors.New("ALERT_MAX_TRACKED_JOBS must be positive")
		}
		cfg.MaxTrackedJobs = parsed
	}
	if raw := strings.TrimSpace(getenv("RETIREMENT_CHECK_COOLDOWN_SECONDS")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return Config{}, errors.New("RETIREMENT_CHECK_COOLDOWN_SECONDS must be positive")
		}
		cfg.RetirementCheckCooldownSeconds = parsed
	}
	if raw := strings.TrimSpace(getenv("ALERT_ENQUEUE_RETIREMENT_CHECKS")); raw != "" {
		parsed, err := parseEnabled(raw)
		if err != nil {
			return Config{}, fmt.Errorf("ALERT_ENQUEUE_RETIREMENT_CHECKS: %w", err)
		}
		cfg.EnqueueRetirementChecks = parsed
	}
	return cfg, nil
}

func parseEnabled(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true, nil
	case "0", "false", "no":
		return false, nil
	default:
		return false, errors.New("must be 1/0")
	}
}

func parseSentinels(raw string) []string {
	if raw == "" {
		return nil
	}
	var addrs []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || !strings.Contains(entry, ":") {
			continue
		}
		addrs = append(addrs, entry)
	}
	return addrs
}
