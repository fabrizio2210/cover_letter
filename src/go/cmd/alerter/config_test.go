package main

import (
	"testing"
	"time"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(envMap(map[string]string{
		"MONGO_HOST":   "mongodb://mongo:27017/",
		"APP_BASE_URL": "https://jobs.example.com/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PollInterval != 5*time.Minute || cfg.DigestHourUTC != 8 || cfg.WeeklyDayUTC != 1 || cfg.MaxEmailItems != 25 || cfg.MaxTrackedJobs != 500 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.EmailQueueName != "emails_to_send" || cfg.RetirementQueueName != "enrichment_retiring_jobs_queue" {
		t.Fatalf("unexpected queue defaults: %+v", cfg)
	}
	if !cfg.EnqueueRetirementChecks || cfg.AppBaseURL != "https://jobs.example.com" || cfg.RedisHost != "localhost" || cfg.RedisPort != "6379" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := LoadConfig(envMap(map[string]string{
		"MONGO_HOST":           "mongodb://mongo:27017/",
		"REDIS_HOST":           "redis",
		"REDIS_PORT":           "6380",
		"EMAILS_TO_SEND_QUEUE": "mailq",
		"CRAWLER_ENRICHMENT_RETIRING_JOBS_QUEUE_NAME": "retireq",
		"APP_BASE_URL":                      "http://localhost:4200/",
		"ALERT_POLL_INTERVAL":               "30s",
		"ALERT_DIGEST_HOUR_UTC":             "6",
		"ALERT_WEEKLY_DAY_UTC":              "3",
		"ALERT_MAX_EMAIL_ITEMS":             "5",
		"ALERT_MAX_TRACKED_JOBS":            "250",
		"RETIREMENT_CHECK_COOLDOWN_SECONDS": "1800",
		"ALERT_ENQUEUE_RETIREMENT_CHECKS":   "0",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RedisHost != "redis" || cfg.RedisPort != "6380" || cfg.EmailQueueName != "mailq" || cfg.RetirementQueueName != "retireq" {
		t.Fatalf("unexpected override config: %+v", cfg)
	}
	if cfg.PollInterval != 30*time.Second || cfg.DigestHourUTC != 6 || cfg.WeeklyDayUTC != 3 || cfg.MaxEmailItems != 5 || cfg.MaxTrackedJobs != 250 || cfg.RetirementCheckCooldownSeconds != 1800 {
		t.Fatalf("unexpected scheduling config: %+v", cfg)
	}
	if cfg.EnqueueRetirementChecks {
		t.Fatal("expected retirement checks disabled")
	}
}

func TestLoadConfigValidatesInputs(t *testing.T) {
	base := map[string]string{
		"MONGO_HOST":   "mongodb://mongo:27017/",
		"APP_BASE_URL": "https://jobs.example.com",
	}
	cases := []struct {
		name   string
		change func(map[string]string)
	}{
		{"missing mongo", func(m map[string]string) { delete(m, "MONGO_HOST") }},
		{"missing base url", func(m map[string]string) { delete(m, "APP_BASE_URL") }},
		{"relative base url", func(m map[string]string) { m["APP_BASE_URL"] = "/dashboard" }},
		{"bad poll", func(m map[string]string) { m["ALERT_POLL_INTERVAL"] = "0s" }},
		{"bad hour", func(m map[string]string) { m["ALERT_DIGEST_HOUR_UTC"] = "24" }},
		{"bad weekday", func(m map[string]string) { m["ALERT_WEEKLY_DAY_UTC"] = "7" }},
		{"bad max", func(m map[string]string) { m["ALERT_MAX_EMAIL_ITEMS"] = "0" }},
		{"bad tracked jobs", func(m map[string]string) { m["ALERT_MAX_TRACKED_JOBS"] = "0" }},
		{"bad retirement cooldown", func(m map[string]string) { m["RETIREMENT_CHECK_COOLDOWN_SECONDS"] = "0" }},
		{"bad bool", func(m map[string]string) { m["ALERT_ENQUEUE_RETIREMENT_CHECKS"] = "maybe" }},
		{"sentinel without master", func(m map[string]string) { m["REDIS_SENTINELS"] = "sentinel:26379" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{}
			for k, v := range base {
				values[k] = v
			}
			tc.change(values)
			if _, err := LoadConfig(envMap(values)); err == nil {
				t.Fatal("expected configuration error")
			}
		})
	}
}
