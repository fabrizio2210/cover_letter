package main

import (
	"io"
	"log/slog"
	"strings"
)

func newLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func redactError(err error, env Envelope) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if env.To != "" {
		msg = strings.ReplaceAll(msg, env.To, maskRecipient(env.To))
	}
	return msg
}
