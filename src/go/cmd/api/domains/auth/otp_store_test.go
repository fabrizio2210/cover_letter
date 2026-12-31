package auth

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
)

func newOTPTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return server, client
}

func testChallenge(id string, emailDigest string, linkDigest string) OTPChallenge {
	return OTPChallenge{
		ID:              id,
		EmailDigest:     emailDigest,
		Sub:             "0123456789abcdef0123456789abcdef",
		CodeMAC:         "code-mac-" + id,
		LinkTokenDigest: linkDigest,
	}
}

func TestRedisOTPStoreBeginsReplacesAndRollsBack(t *testing.T) {
	server, client := newOTPTestRedis(t)
	store := NewRedisOTPStore(client)
	ctx := context.Background()
	digest := "email-digest"

	first := testChallenge("challenge-1", digest, "link-1")
	result, err := store.BeginSend(ctx, first, true, true)
	if err != nil || !result.Allowed {
		t.Fatalf("first send failed: %+v, %v", result, err)
	}
	if !server.Exists(otpKeyPrefix + "link:link-1") {
		t.Fatal("first link index missing")
	}

	server.FastForward(otpSendCooldownTTL + time.Second)
	second := testChallenge("challenge-2", digest, "link-2")
	result, err = store.BeginSend(ctx, second, true, true)
	if err != nil || !result.Allowed {
		t.Fatalf("replacement send failed: %+v, %v", result, err)
	}
	if server.Exists(otpKeyPrefix + "link:link-1") {
		t.Fatal("superseded link index was not removed")
	}
	if !server.Exists(otpKeyPrefix + "link:link-2") {
		t.Fatal("new link index missing")
	}
	count, _ := client.Get(ctx, otpKeyPrefix+"sends:"+digest).Int()
	if count != 2 {
		t.Fatalf("send count = %d, want 2", count)
	}

	// Rollback of the superseded request must not remove the newer challenge.
	if err := store.RollbackSend(ctx, first); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if !server.Exists(otpKeyPrefix + "challenge:" + digest) {
		t.Fatal("rollback removed a newer challenge")
	}

	// A matching rollback removes challenge/link/cooldown and decrements count.
	server.FastForward(otpSendCooldownTTL + time.Second)
	third := testChallenge("challenge-3", digest, "link-3")
	if result, err = store.BeginSend(ctx, third, true, true); err != nil || !result.Allowed {
		t.Fatalf("third send failed: %+v, %v", result, err)
	}
	if err := store.RollbackSend(ctx, third); err != nil {
		t.Fatalf("rollback current: %v", err)
	}
	for _, key := range []string{otpKeyPrefix + "challenge:" + digest, otpKeyPrefix + "link:link-3", otpKeyPrefix + "cooldown:" + digest} {
		if server.Exists(key) {
			t.Fatalf("rollback left key %s", key)
		}
	}
	count, _ = client.Get(ctx, otpKeyPrefix+"sends:"+digest).Int()
	if count != 2 {
		t.Fatalf("send count after rollback = %d, want 2", count)
	}
}

func TestRedisOTPStoreLimitsAndNonAllowlistedAdmission(t *testing.T) {
	server, client := newOTPTestRedis(t)
	store := NewRedisOTPStore(client)
	ctx := context.Background()
	digest := "denied-digest"

	for i := 1; i <= otpMaxSends; i++ {
		if i > 1 {
			server.FastForward(otpSendCooldownTTL + time.Second)
		}
		result, err := store.BeginSend(ctx, OTPChallenge{EmailDigest: digest}, false, false)
		if err != nil || !result.Allowed {
			t.Fatalf("admission %d: %+v, %v", i, result, err)
		}
		if server.Exists(otpKeyPrefix + "challenge:" + digest) {
			t.Fatal("non-allowlisted request staged a challenge")
		}
	}
	server.FastForward(otpSendCooldownTTL + time.Second)
	result, err := store.BeginSend(ctx, OTPChallenge{EmailDigest: digest}, false, false)
	if err != nil || result.Allowed || result.Reason != otpReasonLimit || result.RetryAfter <= 0 {
		t.Fatalf("expected hourly limit, got %+v, %v", result, err)
	}

	server.FastForward(otpHourlyWindow + time.Second)
	result, err = store.BeginSend(ctx, testChallenge("bad-config", digest, "bad-link"), true, false)
	if err != nil || result.Allowed || result.Reason != otpReasonConfig {
		t.Fatalf("expected config refusal, got %+v, %v", result, err)
	}
	if server.Exists(otpKeyPrefix+"challenge:"+digest) || server.Exists(otpKeyPrefix+"cooldown:"+digest) {
		t.Fatal("config refusal left admission state behind")
	}
}

func TestRedisOTPStoreAttemptsConsumptionAndLinkRedemption(t *testing.T) {
	server, client := newOTPTestRedis(t)
	store := NewRedisOTPStore(client)
	ctx := context.Background()
	digest := "attempt-digest"
	challenge := testChallenge("attempt-challenge", digest, "attempt-link")
	if result, err := store.BeginSend(ctx, challenge, true, true); err != nil || !result.Allowed {
		t.Fatalf("begin: %+v, %v", result, err)
	}

	for i := 1; i <= 5; i++ {
		attempt, err := store.ReserveAttempt(ctx, digest)
		if err != nil || attempt.Status != otpAttemptOK || attempt.Attempts != i {
			t.Fatalf("reserve %d: %+v, %v", i, attempt, err)
		}
		if attempt.Sub != challenge.Sub || attempt.CodeMAC != challenge.CodeMAC || attempt.LinkTokenDigest != challenge.LinkTokenDigest {
			t.Fatalf("reserve returned wrong challenge: %+v", attempt)
		}
	}
	attempt, err := store.ReserveAttempt(ctx, digest)
	if err != nil || attempt.Status != otpAttemptExhaust {
		t.Fatalf("sixth reserve: %+v, %v", attempt, err)
	}
	for _, key := range []string{otpKeyPrefix + "challenge:" + digest, otpKeyPrefix + "link:attempt-link", otpKeyPrefix + "cooldown:" + digest} {
		if server.Exists(key) {
			t.Fatalf("exhaustion left %s", key)
		}
	}

	server.FastForward(otpHourlyWindow)
	challenge = testChallenge("consume-challenge", digest, "consume-link")
	if _, err := store.BeginSend(ctx, challenge, true, true); err != nil {
		t.Fatal(err)
	}
	consumed, err := store.ConsumeCode(ctx, digest, challenge.ID)
	if err != nil || !consumed {
		t.Fatalf("consume: %v, %v", consumed, err)
	}
	if consumed, _ = store.ConsumeCode(ctx, digest, challenge.ID); consumed {
		t.Fatal("code consumed twice")
	}
	if server.Exists(otpKeyPrefix + "link:consume-link") {
		t.Fatal("code consumption left link")
	}

	server.FastForward(otpHourlyWindow)
	challenge = testChallenge("link-challenge", digest, "redeem-link")
	if _, err := store.BeginSend(ctx, challenge, true, true); err != nil {
		t.Fatal(err)
	}
	sub, ok, err := store.RedeemLink(ctx, "redeem-link")
	if err != nil || !ok || sub != challenge.Sub {
		t.Fatalf("redeem link: %q, %v, %v", sub, ok, err)
	}
	if _, ok, _ = store.RedeemLink(ctx, "redeem-link"); ok {
		t.Fatal("link redeemed twice")
	}
	if consumed, _ = store.ConsumeCode(ctx, digest, challenge.ID); consumed {
		t.Fatal("code consumed after link redemption")
	}

	// A stale link cannot remove a newer challenge.
	challenge = testChallenge("stale-old", digest, "stale-link")
	if _, err := store.BeginSend(ctx, challenge, true, true); err != nil {
		t.Fatal(err)
	}
	_, _ = client.Set(ctx, otpKeyPrefix+"link:stale-link", digest+":stale-old", time.Minute).Result()
	server.FastForward(otpSendCooldownTTL + time.Second)
	newer := testChallenge("newer", digest, "newer-link")
	if _, err := store.BeginSend(ctx, newer, true, true); err != nil {
		t.Fatal(err)
	}
	// Recreate a stale index pointing at the old challenge ID.
	_, _ = client.Set(ctx, otpKeyPrefix+"link:stale-link", digest+":stale-old", time.Minute).Result()
	if _, ok, _ := store.RedeemLink(ctx, "stale-link"); ok {
		t.Fatal("stale link redeemed")
	}
	if !server.Exists(otpKeyPrefix + "challenge:" + digest) {
		t.Fatal("stale link removed newer challenge")
	}
}
