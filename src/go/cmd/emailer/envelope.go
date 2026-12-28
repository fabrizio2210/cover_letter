package main

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"
)

const (
	TypeCoverLetter     = "cover_letter"
	TypeOTP             = "otp"
	TypeJobNotification = "job_notification"
)

// Envelope is the generic outgoing email message consumed from Redis.
type Envelope struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"`
}

// ParseEnvelope decodes and validates a queue payload. Unknown JSON fields are ignored.
func ParseEnvelope(data []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, fmt.Errorf("decode envelope: %w", err)
	}
	if err := validateEnvelope(&env); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

func validateEnvelope(env *Envelope) error {
	if strings.TrimSpace(env.Type) == "" {
		return fmt.Errorf("missing type")
	}
	switch env.Type {
	case TypeCoverLetter, TypeOTP, TypeJobNotification:
	default:
		return fmt.Errorf("unknown type %q", env.Type)
	}

	if strings.TrimSpace(env.To) == "" {
		return fmt.Errorf("missing to")
	}
	if containsCRLF(env.To) {
		return fmt.Errorf("to contains CR or LF")
	}
	toAddr, err := mail.ParseAddress(env.To)
	if err != nil {
		return fmt.Errorf("invalid to address: %w", err)
	}
	env.To = toAddr.Address

	if strings.TrimSpace(env.Subject) == "" {
		return fmt.Errorf("missing subject")
	}
	if containsCRLF(env.Subject) {
		return fmt.Errorf("subject contains CR or LF")
	}
	if strings.TrimSpace(env.HTML) == "" {
		return fmt.Errorf("missing html")
	}
	if env.ReplyTo != "" {
		if containsCRLF(env.ReplyTo) {
			return fmt.Errorf("reply_to contains CR or LF")
		}
		replyAddr, err := mail.ParseAddress(env.ReplyTo)
		if err != nil {
			return fmt.Errorf("invalid reply_to address: %w", err)
		}
		env.ReplyTo = replyAddr.Address
	}
	if env.Text != "" && strings.TrimSpace(env.Text) == "" {
		return fmt.Errorf("text must be non-empty when present")
	}
	return nil
}

func containsCRLF(value string) bool {
	return strings.ContainsAny(value, "\r\n")
}

func maskRecipient(addr string) string {
	at := strings.LastIndex(addr, "@")
	if at <= 0 {
		return "***"
	}
	return addr[:1] + "***" + addr[at:]
}
