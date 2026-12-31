package main

import (
	"testing"
	"time"
)

func envMap(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func validConfigEnv() map[string]string {
	return map[string]string{
		"SMTP_HOST":     "smtp.example.com",
		"SMTP_FROM":     "jobs@example.com",
		"SMTP_USERNAME": "user",
		"SMTP_PASSWORD": "pass",
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := LoadConfig(envMap(validConfigEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.QueueName != "emails_to_send" {
		t.Fatalf("unexpected queue name: %q", cfg.QueueName)
	}
	if cfg.SMTPPort != 25 {
		t.Fatalf("unexpected port: %d", cfg.SMTPPort)
	}
	if cfg.SMTPTLSMode != "starttls" {
		t.Fatalf("unexpected tls mode: %q", cfg.SMTPTLSMode)
	}
	if cfg.DialTimeout != 10*time.Second || cfg.MessageTimeout != 30*time.Second {
		t.Fatalf("unexpected timeouts: %s/%s", cfg.DialTimeout, cfg.MessageTimeout)
	}
}

func TestLoadConfigTLSMode(t *testing.T) {
	cases := []struct {
		name     string
		port     string
		mode     string
		expected string
	}{
		{name: "port 465 defaults to implicit", port: "465", expected: "implicit"},
		{name: "port 587 defaults to starttls", port: "587", expected: "starttls"},
		{name: "explicit starttls on 465", port: "465", mode: "starttls", expected: "starttls"},
		{name: "explicit implicit on 587", port: "587", mode: "implicit", expected: "implicit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validConfigEnv()
			env["SMTP_PORT"] = tc.port
			if tc.mode != "" {
				env["SMTP_TLS_MODE"] = tc.mode
			}
			cfg, err := LoadConfig(envMap(env))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.SMTPTLSMode != tc.expected {
				t.Fatalf("unexpected tls mode: %q", cfg.SMTPTLSMode)
			}
		})
	}
}

func TestLoadConfigOverridesAndFromName(t *testing.T) {
	env := validConfigEnv()
	env["EMAILS_TO_SEND_QUEUE"] = "custom"
	env["SMTP_PORT"] = "2525"
	env["SMTP_FROM"] = "Jane Doe <jane@example.com>"
	env["SMTP_DIAL_TIMEOUT"] = "2s"
	env["SMTP_MESSAGE_TIMEOUT"] = "12s"

	cfg, err := LoadConfig(envMap(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.QueueName != "custom" || cfg.SMTPPort != 2525 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.SMTPFrom != "jane@example.com" || cfg.SMTPFromName != "Jane Doe" {
		t.Fatalf("unexpected sender: %q / %q", cfg.SMTPFrom, cfg.SMTPFromName)
	}
	if cfg.DialTimeout != 2*time.Second || cfg.MessageTimeout != 12*time.Second {
		t.Fatalf("unexpected timeouts: %s/%s", cfg.DialTimeout, cfg.MessageTimeout)
	}
}

func TestLoadConfigValidationErrors(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{"missing host", "SMTP_HOST", ""},
		{"missing from", "SMTP_FROM", ""},
		{"missing username", "SMTP_USERNAME", ""},
		{"missing password", "SMTP_PASSWORD", ""},
		{"bad port text", "SMTP_PORT", "abc"},
		{"bad port range", "SMTP_PORT", "70000"},
		{"bad tls mode", "SMTP_TLS_MODE", "ssl"},
		{"bad dial timeout", "SMTP_DIAL_TIMEOUT", "nope"},
		{"zero message timeout", "SMTP_MESSAGE_TIMEOUT", "0s"},
		{"bad from", "SMTP_FROM", "not-an-address"},
		{"crlf from name", "SMTP_FROM_NAME", "Jane\r\nBcc: x@example.com"},
		{"crlf host", "SMTP_HOST", "smtp.example.com\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := validConfigEnv()
			env[tc.key] = tc.value
			if _, err := LoadConfig(envMap(env)); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
