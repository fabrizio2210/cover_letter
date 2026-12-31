package auth

import (
	"context"
	"testing"
	"time"
)

func passwordGuardTestPolicy() PasswordPolicy {
	return PasswordPolicy{
		Threshold:      3,
		BaseDelay:      time.Minute,
		MaxDelay:       4 * time.Minute,
		Retention:      24 * time.Hour,
		ResetOnSuccess: true,
	}
}

func TestRedisAuthGuardPasswordLockoutBackoffAndReset(t *testing.T) {
	_, client := newOTPTestRedis(t)
	now := time.Unix(1_800_000_000, 0)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	guard.now = func() time.Time { return now }
	check := PasswordCheck{Scope: "login-account", Identifier: "owner@example.com", Policy: passwordGuardTestPolicy()}
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{check})
		if err != nil || !decision.Allowed {
			t.Fatalf("attempt %d: allowed=%v err=%v", i+1, decision.Allowed, err)
		}
		if err := guard.Finish(ctx, reservation, attemptResultFailure); err != nil {
			t.Fatalf("finish failure: %v", err)
		}
	}

	_, decision, err := guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil {
		t.Fatalf("reserve locked: %v", err)
	}
	if decision.Allowed || decision.RetryAfter != time.Minute {
		t.Fatalf("expected one minute lockout, got %+v", decision)
	}

	now = now.Add(time.Minute + time.Millisecond)
	reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil || !decision.Allowed {
		t.Fatalf("probe after cooldown should be allowed: %+v err=%v", decision, err)
	}
	if err := guard.Finish(ctx, reservation, attemptResultFailure); err != nil {
		t.Fatalf("finish second failure: %v", err)
	}
	_, decision, err = guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil {
		t.Fatalf("reserve escalated: %v", err)
	}
	if decision.Allowed || decision.RetryAfter != 2*time.Minute {
		t.Fatalf("expected escalated two minute lockout, got %+v", decision)
	}

	now = now.Add(2*time.Minute + time.Millisecond)
	reservation, decision, err = guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil || !decision.Allowed {
		t.Fatalf("probe after escalated cooldown should be allowed: %+v err=%v", decision, err)
	}
	if err := guard.Finish(ctx, reservation, attemptResultSuccess); err != nil {
		t.Fatalf("finish success: %v", err)
	}
	reservation, decision, err = guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil || !decision.Allowed {
		t.Fatalf("success should reset account failures: %+v err=%v", decision, err)
	}
	if err := guard.Finish(ctx, reservation, attemptResultCancel); err != nil {
		t.Fatalf("cancel: %v", err)
	}
}

func TestRedisAuthGuardSuccessDoesNotResetNonAccountBucket(t *testing.T) {
	_, client := newOTPTestRedis(t)
	now := time.Unix(1_800_000_000, 0)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	guard.now = func() time.Time { return now }
	policy := passwordGuardTestPolicy()
	policy.ResetOnSuccess = false
	check := PasswordCheck{Scope: "login-ip", Identifier: "203.0.113.10", Policy: policy}
	ctx := context.Background()

	for i := 0; i < policy.Threshold; i++ {
		reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{check})
		if err != nil || !decision.Allowed {
			t.Fatalf("attempt %d: %+v err=%v", i+1, decision, err)
		}
		if err := guard.Finish(ctx, reservation, attemptResultFailure); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Minute + time.Millisecond)
	reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil || !decision.Allowed {
		t.Fatalf("probe should be allowed: %+v err=%v", decision, err)
	}
	if err := guard.Finish(ctx, reservation, attemptResultSuccess); err != nil {
		t.Fatal(err)
	}
	// A successful login releases its own in-flight attempt but does not erase
	// prior IP failures, so the next request is only another single probe.
	reservation, decision, err = guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil || !decision.Allowed {
		t.Fatalf("single probe after success should be allowed: %+v err=%v", decision, err)
	}
	_, decision, err = guard.Reserve(ctx, []PasswordCheck{check})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Allowed {
		t.Fatal("non-account bucket allowed too many concurrent probes")
	}
	if err := guard.Finish(ctx, reservation, attemptResultCancel); err != nil {
		t.Fatal(err)
	}
}

func TestRedisAuthGuardReserveCancelsEarlierChecksOnDenial(t *testing.T) {
	_, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	ctx := context.Background()
	policy := passwordGuardTestPolicy()
	account := PasswordCheck{Scope: "account", Identifier: "owner@example.com", Policy: policy}
	ip := PasswordCheck{Scope: "ip", Identifier: "203.0.113.10", Policy: policy}

	for i := 0; i < policy.Threshold; i++ {
		reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{ip})
		if err != nil || !decision.Allowed {
			t.Fatalf("setup reserve: %+v err=%v", decision, err)
		}
		if err := guard.Finish(ctx, reservation, attemptResultFailure); err != nil {
			t.Fatal(err)
		}
	}
	_, decision, err := guard.Reserve(ctx, []PasswordCheck{account, ip})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Allowed {
		t.Fatal("expected denial from locked IP check")
	}
	// The account check ran first and was reserved; denial must release it so
	// it does not consume account capacity.
	reservation, decision, err := guard.Reserve(ctx, []PasswordCheck{account})
	if err != nil || !decision.Allowed {
		t.Fatalf("account capacity was leaked: %+v err=%v", decision, err)
	}
	if err := guard.Finish(ctx, reservation, attemptResultCancel); err != nil {
		t.Fatal(err)
	}
}

func TestRedisAuthGuardWindowLimit(t *testing.T) {
	server, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	ctx := context.Background()
	policy := WindowPolicy{Limit: 2, Window: time.Minute}

	for i := 0; i < 2; i++ {
		decision, err := guard.Allow(ctx, "otp", "203.0.113.10", policy)
		if err != nil || !decision.Allowed {
			t.Fatalf("request %d: %+v err=%v", i+1, decision, err)
		}
	}
	decision, err := guard.Allow(ctx, "otp", "203.0.113.10", policy)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Allowed || decision.RetryAfter <= 0 || decision.RetryAfter > time.Minute {
		t.Fatalf("unexpected denied decision: %+v", decision)
	}
	server.FastForward(time.Minute + time.Second)
	decision, err = guard.Allow(ctx, "otp", "203.0.113.10", policy)
	if err != nil || !decision.Allowed {
		t.Fatalf("window did not expire: %+v err=%v", decision, err)
	}
}

func TestRedisAuthGuardKeysDoNotExposeIdentifiers(t *testing.T) {
	server, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	_, _ = guard.Allow(context.Background(), "otp", "owner@example.com", WindowPolicy{Limit: 1, Window: time.Minute})
	dump := server.Dump()
	if contains(dump, "owner@example.com") {
		t.Fatal("raw identifier leaked into Redis keys")
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) && (func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	})()
}
