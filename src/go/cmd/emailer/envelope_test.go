package main

import (
	"strings"
	"testing"
)

func TestParseEnvelopeValidAndIgnoredFields(t *testing.T) {
	raw := `{
		"id": "msg-1",
		"type": "job_notification",
		"to": "Hiring Team <hr@example.com>",
		"subject": "Hello",
		"html": "<p>Body</p>",
		"text": "Body",
		"reply_to": "reply@example.com",
		"extra": "ignored"
	}`
	env, err := ParseEnvelope([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if env.ID != "msg-1" || env.Type != TypeJobNotification || env.To != "hr@example.com" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	if env.ReplyTo != "reply@example.com" || env.Text != "Body" {
		t.Fatalf("unexpected optional fields: %+v", env)
	}
}

func TestParseEnvelopeValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"invalid json", `{`},
		{"unknown type", `{"type":"spam","to":"a@example.com","subject":"s","html":"h"}`},
		{"removed cover letter type", `{"type":"cover_letter","to":"a@example.com","subject":"s","html":"h"}`},
		{"missing to", `{"type":"otp","subject":"s","html":"h"}`},
		{"missing subject", `{"type":"otp","to":"a@example.com","html":"h"}`},
		{"missing html", `{"type":"otp","to":"a@example.com","subject":"s"}`},
		{"invalid to", `{"type":"otp","to":"nope","subject":"s","html":"h"}`},
		{"crlf subject", `{"type":"otp","to":"a@example.com","subject":"s\r\nBcc: x@example.com","html":"h"}`},
		{"crlf to", `{"type":"otp","to":"a@example.com\r\n","subject":"s","html":"h"}`},
		{"invalid reply_to", `{"type":"otp","to":"a@example.com","subject":"s","html":"h","reply_to":"nope"}`},
		{"blank text", `{"type":"otp","to":"a@example.com","subject":"s","html":"h","text":"  "}`},
		{"wrong field type", `{"type":"otp","to":12,"subject":"s","html":"h"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseEnvelope([]byte(tc.raw)); err == nil {
				t.Fatalf("expected validation error")
			}
		})
	}
}

func TestMaskRecipient(t *testing.T) {
	if got := maskRecipient("jane.doe@example.com"); !strings.HasPrefix(got, "j***@") || strings.Contains(got, "jane") {
		t.Fatalf("unexpected masked address: %q", got)
	}
	if got := maskRecipient("nope"); got != "***" {
		t.Fatalf("unexpected masked value: %q", got)
	}
}
