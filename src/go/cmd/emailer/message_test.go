package main

import (
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestBuildMessageHTMLOnly(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	env := Envelope{
		Type:    TypeJobNotification,
		To:      "hr@example.com",
		Subject: "Café application",
		HTML:    "<p>Hello &amp; welcome</p>",
		ReplyTo: "reply@example.com",
	}
	raw, err := BuildMessage(env, "jobs@example.com", "Jobs Team", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("message not parseable: %v", err)
	}
	if msg.Header.Get("Content-Type") != "text/html; charset=UTF-8" {
		t.Fatalf("unexpected content type: %q", msg.Header.Get("Content-Type"))
	}
	if got := msg.Header.Get("To"); got != "hr@example.com" {
		t.Fatalf("unexpected To: %q", got)
	}
	if got := msg.Header.Get("Reply-To"); got != "reply@example.com" {
		t.Fatalf("unexpected Reply-To: %q", got)
	}
	decoder := &mime.WordDecoder{}
	decoded, err := decoder.DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || decoded != "Café application" {
		t.Fatalf("unexpected subject: %q err=%v", decoded, err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if string(body) != env.HTML {
		t.Fatalf("unexpected HTML body: %q", string(body))
	}
}

func TestBuildMessageMultipartAlternative(t *testing.T) {
	env := Envelope{
		Type:    TypeOTP,
		To:      "user@example.com",
		Subject: "Code",
		HTML:    "<p>Code <strong>123456</strong></p>",
		Text:    "Code 123456",
	}
	raw, err := BuildMessage(env, "jobs@example.com", "", time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("message not parseable: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("unexpected content type: %q err=%v", msg.Header.Get("Content-Type"), err)
	}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	var parts []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read part: %v", err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatalf("decode part: %v", err)
		}
		parts = append(parts, part.Header.Get("Content-Type")+":"+string(body))
	}
	if len(parts) != 2 || parts[0] != "text/plain; charset=UTF-8:Code 123456" || parts[1] != "text/html; charset=UTF-8:"+env.HTML {
		t.Fatalf("unexpected multipart parts: %#v", parts)
	}
}

func TestBuildMessageRejectsHeaderInjection(t *testing.T) {
	env := Envelope{Type: TypeOTP, To: "user@example.com", Subject: "bad\r\nX: y", HTML: "h"}
	if _, err := BuildMessage(env, "jobs@example.com", "", time.Now()); err == nil {
		t.Fatal("expected header injection error")
	}
}
