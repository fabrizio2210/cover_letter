package main

import (
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"time"
)

// Config holds the validated runtime configuration for the emailer worker.
type Config struct {
	QueueName        string
	SMTPHost         string
	SMTPPort         int
	SMTPFrom         string
	SMTPFromName     string
	SMTPUsername     string
	SMTPPassword     string
	SMTPTLSMode      string
	DialTimeout      time.Duration
	MessageTimeout   time.Duration
	HourlySendBudget int
	DailySendBudget  int
}

func LoadConfig(getenv func(string) string) (Config, error) {
	rawHost := getenv("SMTP_HOST")
	if containsCRLF(rawHost) {
		return Config{}, fmt.Errorf("SMTP_HOST must not contain CR or LF")
	}
	rawFrom := getenv("SMTP_FROM")
	if containsCRLF(rawFrom) {
		return Config{}, fmt.Errorf("SMTP_FROM must not contain CR or LF")
	}

	cfg := Config{
		QueueName:        envOrDefault(getenv, "EMAILS_TO_SEND_QUEUE", "emails_to_send"),
		SMTPHost:         strings.TrimSpace(rawHost),
		SMTPPort:         25,
		SMTPFrom:         strings.TrimSpace(rawFrom),
		SMTPFromName:     getenv("SMTP_FROM_NAME"),
		SMTPUsername:     getenv("SMTP_USERNAME"),
		SMTPPassword:     getenv("SMTP_PASSWORD"),
		DialTimeout:      10 * time.Second,
		MessageTimeout:   30 * time.Second,
		HourlySendBudget: 100,
		DailySendBudget:  500,
	}

	if cfg.SMTPHost == "" {
		return Config{}, fmt.Errorf("SMTP_HOST is required")
	}
	if cfg.SMTPFrom == "" {
		return Config{}, fmt.Errorf("SMTP_FROM is required")
	}
	if cfg.SMTPUsername == "" {
		return Config{}, fmt.Errorf("SMTP_USERNAME is required")
	}
	if cfg.SMTPPassword == "" {
		return Config{}, fmt.Errorf("SMTP_PASSWORD is required")
	}
	if rawPort := strings.TrimSpace(getenv("SMTP_PORT")); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("SMTP_PORT must be an integer in 1..65535")
		}
		cfg.SMTPPort = port
	}

	tlsMode := strings.ToLower(strings.TrimSpace(getenv("SMTP_TLS_MODE")))
	if tlsMode == "" {
		if cfg.SMTPPort == 465 {
			tlsMode = "implicit"
		} else {
			tlsMode = "starttls"
		}
	}
	if tlsMode != "starttls" && tlsMode != "implicit" {
		return Config{}, fmt.Errorf("SMTP_TLS_MODE must be starttls or implicit")
	}
	cfg.SMTPTLSMode = tlsMode

	if raw := strings.TrimSpace(getenv("SMTP_DIAL_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("SMTP_DIAL_TIMEOUT must be a positive duration")
		}
		cfg.DialTimeout = d
	}
	if raw := strings.TrimSpace(getenv("SMTP_MESSAGE_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("SMTP_MESSAGE_TIMEOUT must be a positive duration")
		}
		cfg.MessageTimeout = d
	}
	if raw := strings.TrimSpace(getenv("EMAIL_SEND_BUDGET_PER_HOUR")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return Config{}, fmt.Errorf("EMAIL_SEND_BUDGET_PER_HOUR must be a positive integer")
		}
		cfg.HourlySendBudget = value
	}
	if raw := strings.TrimSpace(getenv("EMAIL_SEND_BUDGET_PER_DAY")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return Config{}, fmt.Errorf("EMAIL_SEND_BUDGET_PER_DAY must be a positive integer")
		}
		cfg.DailySendBudget = value
	}

	if containsCRLF(cfg.SMTPFrom) || containsCRLF(cfg.SMTPFromName) {
		return Config{}, fmt.Errorf("SMTP_FROM and SMTP_FROM_NAME must not contain CR or LF")
	}
	fromAddr, err := mail.ParseAddress(cfg.SMTPFrom)
	if err != nil {
		return Config{}, fmt.Errorf("SMTP_FROM must be a valid email address: %w", err)
	}
	cfg.SMTPFrom = fromAddr.Address
	if strings.TrimSpace(cfg.SMTPFromName) == "" && fromAddr.Name != "" {
		cfg.SMTPFromName = fromAddr.Name
	}

	return cfg, nil
}

func envOrDefault(getenv func(string) string, key, fallback string) string {
	if value := strings.TrimSpace(getenv(key)); value != "" {
		return value
	}
	return fallback
}
