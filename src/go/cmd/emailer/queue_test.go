package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeQueueBackend struct {
	claims     []Claim
	processing []string
	acked      []string
	requeued   []struct{ wrapper, payload string }
	claimErr   error
}

func (f *fakeQueueBackend) Claim(ctx context.Context, source, processing string, claimedAt time.Time) (Claim, bool, error) {
	if f.claimErr != nil {
		return Claim{}, false, f.claimErr
	}
	if len(f.claims) == 0 {
		return Claim{}, false, nil
	}
	claim := f.claims[0]
	f.claims = f.claims[1:]
	f.processing = append(f.processing, claim.Wrapper)
	return claim, true, nil
}

func (f *fakeQueueBackend) Ack(ctx context.Context, processing, wrapper string) error {
	f.acked = append(f.acked, wrapper)
	return nil
}

func (f *fakeQueueBackend) Requeue(ctx context.Context, source, processing, wrapper, payload string) error {
	f.requeued = append(f.requeued, struct{ wrapper, payload string }{wrapper, payload})
	return nil
}

func (f *fakeQueueBackend) Processing(ctx context.Context, processing string) ([]string, error) {
	return append([]string(nil), f.processing...), nil
}

type fakeSender struct {
	errs  []error
	calls int
	sent  []Envelope
}

func (f *fakeSender) Send(ctx context.Context, env Envelope) error {
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err == nil {
			f.sent = append(f.sent, env)
			return nil
		}
		return err
	}
	f.sent = append(f.sent, env)
	return nil
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func makeWrapper(t *testing.T, claimedAt time.Time, payload string) string {
	t.Helper()
	wrapper, err := json.Marshal(processingWrapper{
		ClaimedAt: claimedAt,
		Payload:   json.RawMessage(payload),
	})
	if err != nil {
		t.Fatalf("marshal wrapper: %v", err)
	}
	return string(wrapper)
}

func TestRequeueOrphansStaleAndAll(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	oldPayload := `{"type":"otp","to":"a@example.com","subject":"s","html":"h"}`
	recentPayload := `{"type":"otp","to":"b@example.com","subject":"s","html":"h"}`
	oldWrapper := makeWrapper(t, now.Add(-3*time.Minute), oldPayload)
	recentWrapper := makeWrapper(t, now.Add(-30*time.Second), recentPayload)
	malformed := "not-json"

	backend := &fakeQueueBackend{processing: []string{oldWrapper, recentWrapper, malformed}}
	queue := newQueueWithBackend(backend, "emails_to_send", func() time.Time { return now }, testLogger())

	count, err := queue.RequeueOrphans(context.Background(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 || len(backend.requeued) != 2 {
		t.Fatalf("expected 2 stale requeues, got count=%d entries=%+v", count, backend.requeued)
	}
	if backend.requeued[0].payload != oldPayload || backend.requeued[1].payload != malformed {
		t.Fatalf("unexpected requeued payloads: %+v", backend.requeued)
	}

	backend.requeued = nil
	count, err = queue.RequeueOrphans(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 3 || len(backend.requeued) != 3 {
		t.Fatalf("expected all 3 requeued, got count=%d entries=%+v", count, backend.requeued)
	}
}

func TestProcessRetriesThenSucceeds(t *testing.T) {
	raw := []byte(`{"id":"1","type":"otp","to":"a@example.com","subject":"Code","html":"<p>123</p>"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-1"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, testLogger())
	sender := &fakeSender{errs: []error{errors.New("temp 1"), errors.New("temp 2"), nil}}
	worker := NewWorker(Config{}, queue, sender, testLogger())
	worker.sleep = func(ctx context.Context, d time.Duration) error { return nil }

	worker.process(context.Background(), claim)

	if sender.calls != 3 || len(sender.sent) != 1 {
		t.Fatalf("expected 3 calls and 1 sent, got calls=%d sent=%d", sender.calls, len(sender.sent))
	}
	if len(backend.acked) != 1 || backend.acked[0] != "wrapper-1" {
		t.Fatalf("expected claim acknowledged, got %+v", backend.acked)
	}
}

func TestProcessExhaustsAttemptsAndDrops(t *testing.T) {
	raw := []byte(`{"type":"job_notification","to":"a@example.com","subject":"s","html":"h"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-2"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, testLogger())
	sender := &fakeSender{errs: []error{errors.New("e1"), errors.New("e2"), errors.New("e3")}}
	worker := NewWorker(Config{}, queue, sender, testLogger())
	worker.sleep = func(ctx context.Context, d time.Duration) error { return nil }

	worker.process(context.Background(), claim)

	if sender.calls != 3 {
		t.Fatalf("expected 3 attempts, got %d", sender.calls)
	}
	if len(backend.acked) != 1 {
		t.Fatalf("expected message removed from processing after exhaustion, got %+v", backend.acked)
	}
}

func TestProcessRejectsInvalidEnvelopeWithoutSending(t *testing.T) {
	claim := Claim{Payload: []byte(`{"type":"spam"}`), Wrapper: "wrapper-3"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, testLogger())
	sender := &fakeSender{}
	worker := NewWorker(Config{}, queue, sender, testLogger())

	worker.process(context.Background(), claim)

	if sender.calls != 0 {
		t.Fatalf("expected no SMTP calls, got %d", sender.calls)
	}
	if len(backend.acked) != 1 {
		t.Fatalf("expected invalid envelope acknowledged")
	}
}

func TestProcessLeavesMessageOnShutdownDuringBackoff(t *testing.T) {
	raw := []byte(`{"type":"otp","to":"a@example.com","subject":"s","html":"h"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-4"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, testLogger())
	sender := &fakeSender{errs: []error{errors.New("e1")}}
	worker := NewWorker(Config{}, queue, sender, testLogger())
	worker.sleep = func(ctx context.Context, d time.Duration) error { return context.Canceled }

	worker.process(context.Background(), claim)

	if sender.calls != 1 {
		t.Fatalf("expected 1 attempt before shutdown, got %d", sender.calls)
	}
	if len(backend.acked) != 0 {
		t.Fatalf("expected message left in processing, got acked %+v", backend.acked)
	}
}
