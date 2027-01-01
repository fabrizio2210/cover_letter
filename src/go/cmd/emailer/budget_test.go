package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/go-redis/redis/v8"
)

type fakeBudgetClient struct {
	hourlyCount int
	dailyCount  int
	evalErr     error
	calls       int
	lastKeys    []string
}

func (f *fakeBudgetClient) Eval(ctx context.Context, script string, keys []string, args ...interface{}) *redis.Cmd {
	f.calls++
	f.lastKeys = append([]string(nil), keys...)
	cmd := redis.NewCmd(ctx)
	if f.evalErr != nil {
		cmd.SetErr(f.evalErr)
		return cmd
	}
	hourLimit := int(redisInt64(args[0]))
	dailyLimit := int(redisInt64(args[1]))
	hourTTL := redisInt64(args[2])
	dayTTL := redisInt64(args[3])
	if f.hourlyCount >= hourLimit {
		cmd.SetVal([]interface{}{int64(0), hourTTL, "hourly_budget_exhausted"})
		return cmd
	}
	if f.dailyCount >= dailyLimit {
		cmd.SetVal([]interface{}{int64(0), dayTTL, "daily_budget_exhausted"})
		return cmd
	}
	if script == emailBudgetReserveScript {
		f.hourlyCount++
		f.dailyCount++
	}
	cmd.SetVal([]interface{}{int64(1), int64(0), "ok"})
	return cmd
}

func testBudget(now time.Time) *RedisEmailBudget {
	return &RedisEmailBudget{
		client:      &fakeBudgetClient{},
		hourlyLimit: 2,
		dailyLimit:  3,
		now:         func() time.Time { return now },
	}
}

func TestLoadConfigSendBudgetDefaultsAndValidation(t *testing.T) {
	base := map[string]string{
		"SMTP_HOST":     "smtp.example.com",
		"SMTP_FROM":     "from@example.com",
		"SMTP_USERNAME": "user",
		"SMTP_PASSWORD": "pass",
	}
	cfg, err := LoadConfig(func(key string) string { return base[key] })
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.HourlySendBudget != 100 || cfg.DailySendBudget != 500 {
		t.Fatalf("unexpected budget defaults: %+v", cfg)
	}
	base["EMAIL_SEND_BUDGET_PER_HOUR"] = "7"
	base["EMAIL_SEND_BUDGET_PER_DAY"] = "70"
	cfg, err = LoadConfig(func(key string) string { return base[key] })
	if err != nil || cfg.HourlySendBudget != 7 || cfg.DailySendBudget != 70 {
		t.Fatalf("unexpected budget overrides: %+v err=%v", cfg, err)
	}
	for _, env := range []string{"EMAIL_SEND_BUDGET_PER_HOUR", "EMAIL_SEND_BUDGET_PER_DAY"} {
		raw := map[string]string{}
		for k, v := range base {
			raw[k] = v
		}
		raw[env] = "0"
		if _, err := LoadConfig(func(key string) string { return raw[key] }); err == nil {
			t.Fatalf("expected invalid %s to fail", env)
		}
	}
}

func TestRedisEmailBudgetWindowsAndReserve(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 30, 0, 0, time.UTC)
	b := testBudget(now)
	fake := b.client.(*fakeBudgetClient)
	ctx := context.Background()

	if decision, err := b.Check(ctx); err != nil || !decision.Allowed {
		t.Fatalf("expected check allowed, got %#v err=%v", decision, err)
	}
	if fake.calls != 1 || len(fake.lastKeys) != 2 {
		t.Fatalf("unexpected check client calls: %+v", fake)
	}
	if fake.lastKeys[0] != "coverletter:emailer:budget:hour:2026010112" || fake.lastKeys[1] != "coverletter:emailer:budget:day:20260101" {
		t.Fatalf("unexpected window keys: %v", fake.lastKeys)
	}

	for i := 0; i < 2; i++ {
		if decision, err := b.Reserve(ctx); err != nil || !decision.Allowed {
			t.Fatalf("expected reserve %d allowed, got %#v err=%v", i, decision, err)
		}
	}
	hourDenied, err := b.Reserve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if hourDenied.Allowed || hourDenied.Reason != "hourly_budget_exhausted" || hourDenied.RetryAfter <= 0 || hourDenied.RetryAfter > time.Hour {
		t.Fatalf("expected hourly denial, got %#v", hourDenied)
	}

	fake.hourlyCount = 0
	fake.dailyCount = 3
	dayDenied, err := b.Reserve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dayDenied.Allowed || dayDenied.Reason != "daily_budget_exhausted" || dayDenied.RetryAfter <= 0 || dayDenied.RetryAfter > 24*time.Hour {
		t.Fatalf("expected daily denial, got %#v", dayDenied)
	}

	fake.evalErr = errors.New("redis down")
	if _, err := b.Check(ctx); err == nil {
		t.Fatal("expected Redis error to propagate")
	}
	decision, err := b.Reserve(ctx)
	if err == nil || decision.Allowed {
		t.Fatalf("expected fail-closed reserve error, got %#v err=%v", decision, err)
	}
}

func TestRedisEmailBudgetRollsToNextWindowKeys(t *testing.T) {
	now := time.Date(2026, 1, 1, 23, 59, 59, 0, time.UTC)
	b := testBudget(now)
	b.client = &fakeBudgetClient{hourlyCount: 2}
	fake := b.client.(*fakeBudgetClient)
	if decision, _ := b.Check(context.Background()); decision.Allowed {
		t.Fatal("expected hourly limit in current window")
	}
	b.now = func() time.Time { return now.Add(2 * time.Second) }
	fake.hourlyCount = 0
	if decision, err := b.Check(context.Background()); err != nil || !decision.Allowed {
		t.Fatalf("expected allowed after hour rollover, got %#v err=%v", decision, err)
	}
	if fake.lastKeys[0] != "coverletter:emailer:budget:hour:2026010200" || fake.lastKeys[1] != "coverletter:emailer:budget:day:20260102" {
		t.Fatalf("unexpected rollover keys: %v", fake.lastKeys)
	}
}

type fakeEmailBudget struct {
	checkDecision   EmailBudgetDecision
	reserveDecision EmailBudgetDecision
	checkErr        error
	reserveErr      error
	checkCalls      int
	reserveCalls    int
}

func (f *fakeEmailBudget) Check(context.Context) (EmailBudgetDecision, error) {
	f.checkCalls++
	return f.checkDecision, f.checkErr
}

func (f *fakeEmailBudget) Reserve(context.Context) (EmailBudgetDecision, error) {
	f.reserveCalls++
	return f.reserveDecision, f.reserveErr
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestWorkerPausesBeforeClaimWhenBudgetBlocked(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	budget := &fakeEmailBudget{
		checkDecision: EmailBudgetDecision{Allowed: false, Reason: "hourly_budget_exhausted", RetryAfter: 2 * time.Hour},
	}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, discardLogger())
	sender := &fakeSender{}
	worker := NewWorker(Config{}, queue, sender, discardLogger(), budget)
	var slept time.Duration
	worker.sleep = func(ctx context.Context, d time.Duration) error {
		slept = d
		cancel()
		return ctx.Err()
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if budget.checkCalls != 1 || slept != 30*time.Second {
		t.Fatalf("expected blocked check with capped backoff, calls=%d slept=%v", budget.checkCalls, slept)
	}
	if sender.calls != 0 || len(backend.acked) != 0 || len(backend.requeued) != 0 {
		t.Fatalf("blocked budget must not claim/send: sender=%d acked=%v requeued=%v", sender.calls, backend.acked, backend.requeued)
	}
}

func TestWorkerFailsClosedWhenBudgetCheckErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	budget := &fakeEmailBudget{checkErr: errors.New("redis down")}
	queue := newQueueWithBackend(&fakeQueueBackend{}, "emails_to_send", nil, discardLogger())
	worker := NewWorker(Config{}, queue, &fakeSender{}, discardLogger(), budget)
	worker.pollInterval = 3 * time.Second
	var slept time.Duration
	worker.sleep = func(ctx context.Context, d time.Duration) error {
		slept = d
		cancel()
		return ctx.Err()
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if budget.checkCalls != 1 || slept != 3*time.Second {
		t.Fatalf("expected pause with poll interval, calls=%d slept=%v", budget.checkCalls, slept)
	}
}

func TestWorkerReservesPerRetryAttempt(t *testing.T) {
	raw := []byte(`{"id":"1","type":"otp","to":"a@example.com","subject":"Code","html":"<p>123</p>"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-1"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, discardLogger())
	sender := &fakeSender{errs: []error{errors.New("temp"), nil}}
	budget := &fakeEmailBudget{reserveDecision: EmailBudgetDecision{Allowed: true}}
	worker := NewWorker(Config{}, queue, sender, discardLogger(), budget)
	worker.sleep = func(context.Context, time.Duration) error { return nil }
	worker.process(context.Background(), claim)
	if budget.reserveCalls != 2 || sender.calls != 2 {
		t.Fatalf("expected 2 reserves for 2 attempts, reserve=%d sender=%d", budget.reserveCalls, sender.calls)
	}
	if len(backend.acked) != 1 {
		t.Fatalf("expected successful send acked, got %v", backend.acked)
	}
}

func TestWorkerRequeuesWithoutSendingWhenBudgetReserveDenied(t *testing.T) {
	raw := []byte(`{"id":"1","type":"otp","to":"a@example.com","subject":"Code","html":"<p>123</p>"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-1"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, discardLogger())
	sender := &fakeSender{}
	budget := &fakeEmailBudget{reserveDecision: EmailBudgetDecision{Allowed: false, Reason: "daily_budget_exhausted", RetryAfter: time.Hour}}
	worker := NewWorker(Config{}, queue, sender, discardLogger(), budget)
	worker.process(context.Background(), claim)
	if sender.calls != 0 {
		t.Fatalf("expected no SMTP calls, got %d", sender.calls)
	}
	if len(backend.acked) != 0 {
		t.Fatalf("expected no ack, got %v", backend.acked)
	}
	if len(backend.requeued) != 1 || backend.requeued[0].payload != string(raw) {
		t.Fatalf("expected claim requeued, got %+v", backend.requeued)
	}
}

func TestWorkerRequeuesWithoutSendingWhenBudgetReserveErrors(t *testing.T) {
	raw := []byte(`{"id":"1","type":"otp","to":"a@example.com","subject":"Code","html":"<p>123</p>"}`)
	claim := Claim{Payload: raw, Wrapper: "wrapper-1"}
	backend := &fakeQueueBackend{}
	queue := newQueueWithBackend(backend, "emails_to_send", nil, discardLogger())
	sender := &fakeSender{}
	budget := &fakeEmailBudget{reserveErr: errors.New("redis down")}
	worker := NewWorker(Config{}, queue, sender, discardLogger(), budget)
	worker.process(context.Background(), claim)
	if sender.calls != 0 || len(backend.acked) != 0 || len(backend.requeued) != 1 {
		t.Fatalf("expected fail-closed requeue: sender=%d acked=%v requeued=%+v", sender.calls, backend.acked, backend.requeued)
	}
}
