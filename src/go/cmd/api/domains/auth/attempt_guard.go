package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	authGuardKeyPrefix = "coverletter:auth-guard:"

	attemptResultSuccess = "success"
	attemptResultFailure = "failure"
	attemptResultCancel  = "cancel"

	loginAccountFailureThreshold = 5
	loginIPFailureThreshold      = 10
	adminIPFailureThreshold      = 5
	adminGlobalFailureThreshold  = 20
	passwordLockoutBaseDelay     = time.Minute
	passwordLockoutMaxDelay      = time.Hour
	passwordAttemptRetention     = 24 * time.Hour

	otpRequestIPLimit   = 10
	otpRequestIPWindow  = time.Hour
	otpVerifyIPLimit    = 20
	otpVerifyIPWindow   = 15 * time.Minute
	guardRedisOpTimeout = 500 * time.Millisecond
)

type PasswordPolicy struct {
	Threshold      int
	BaseDelay      time.Duration
	MaxDelay       time.Duration
	Retention      time.Duration
	ResetOnSuccess bool
}

type PasswordCheck struct {
	Scope      string
	Identifier string
	Policy     PasswordPolicy
}

type PasswordReservation struct {
	checks []PasswordCheck
}

type AttemptDecision struct {
	Allowed    bool
	RetryAfter time.Duration
}

type PasswordAttemptGuard interface {
	Reserve(ctx context.Context, checks []PasswordCheck) (PasswordReservation, AttemptDecision, error)
	Finish(ctx context.Context, reservation PasswordReservation, result string) error
}

type WindowPolicy struct {
	Limit  int
	Window time.Duration
}

type WindowDecision struct {
	Allowed    bool
	RetryAfter time.Duration
}

type WindowLimiter interface {
	Allow(ctx context.Context, scope string, identifier string, policy WindowPolicy) (WindowDecision, error)
}

type RedisAuthGuard struct {
	client *redis.Client
	key    []byte
	now    func() time.Time
}

func NewRedisAuthGuard(client *redis.Client, keySecret []byte) *RedisAuthGuard {
	return &RedisAuthGuard{client: client, key: keySecret, now: time.Now}
}

func (g *RedisAuthGuard) Reserve(ctx context.Context, checks []PasswordCheck) (PasswordReservation, AttemptDecision, error) {
	reservation := PasswordReservation{}
	for _, check := range checks {
		decision, err := g.reserveOne(ctx, check)
		if err != nil {
			_ = g.finish(ctx, reservation, attemptResultCancel)
			return PasswordReservation{}, AttemptDecision{}, err
		}
		if !decision.Allowed {
			_ = g.finish(ctx, reservation, attemptResultCancel)
			return PasswordReservation{}, decision, nil
		}
		reservation.checks = append(reservation.checks, check)
	}
	return reservation, AttemptDecision{Allowed: true}, nil
}

func (g *RedisAuthGuard) Finish(ctx context.Context, reservation PasswordReservation, result string) error {
	return g.finish(ctx, reservation, result)
}

func (g *RedisAuthGuard) finish(ctx context.Context, reservation PasswordReservation, result string) error {
	var firstErr error
	for _, check := range reservation.checks {
		if err := g.finishOne(ctx, check, result); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (g *RedisAuthGuard) reserveOne(ctx context.Context, check PasswordCheck) (AttemptDecision, error) {
	opCtx, cancel := context.WithTimeout(ctx, guardRedisOpTimeout)
	defer cancel()
	now := g.now().UnixMilli()
	raw, err := g.client.Eval(opCtx, reservePasswordAttemptScript, []string{g.bucketKey("password", check.Scope, check.Identifier)},
		check.Policy.Threshold,
		check.Policy.Retention.Milliseconds(),
		now,
	).Result()
	if err != nil {
		return AttemptDecision{}, err
	}
	values, err := scriptInts(raw, 2)
	if err != nil {
		return AttemptDecision{}, err
	}
	return AttemptDecision{Allowed: values[0] == 1, RetryAfter: time.Duration(values[1]) * time.Millisecond}, nil
}

func (g *RedisAuthGuard) finishOne(ctx context.Context, check PasswordCheck, result string) error {
	opCtx, cancel := context.WithTimeout(ctx, guardRedisOpTimeout)
	defer cancel()
	resetOnSuccess := 0
	if check.Policy.ResetOnSuccess {
		resetOnSuccess = 1
	}
	outcome := 0
	switch result {
	case attemptResultSuccess:
		outcome = 1
	case attemptResultFailure:
		outcome = 2
	case attemptResultCancel:
		outcome = 3
	default:
		return fmt.Errorf("unknown attempt result %q", result)
	}
	_, err := g.client.Eval(opCtx, finishPasswordAttemptScript, []string{g.bucketKey("password", check.Scope, check.Identifier)},
		outcome,
		resetOnSuccess,
		check.Policy.Threshold,
		check.Policy.BaseDelay.Milliseconds(),
		check.Policy.MaxDelay.Milliseconds(),
		check.Policy.Retention.Milliseconds(),
		g.now().UnixMilli(),
	).Result()
	return err
}

func (g *RedisAuthGuard) Allow(ctx context.Context, scope string, identifier string, policy WindowPolicy) (WindowDecision, error) {
	opCtx, cancel := context.WithTimeout(ctx, guardRedisOpTimeout)
	defer cancel()
	raw, err := g.client.Eval(opCtx, windowAllowScript, []string{g.bucketKey("window", scope, identifier)},
		policy.Limit,
		policy.Window.Milliseconds(),
	).Result()
	if err != nil {
		return WindowDecision{}, err
	}
	values, err := scriptInts(raw, 2)
	if err != nil {
		return WindowDecision{}, err
	}
	return WindowDecision{Allowed: values[0] == 1, RetryAfter: time.Duration(values[1]) * time.Millisecond}, nil
}

func (g *RedisAuthGuard) bucketKey(kind, scope, identifier string) string {
	mac := hmac.New(sha256.New, g.key)
	_, _ = mac.Write([]byte(kind))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(scope))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(identifier))
	return authGuardKeyPrefix + kind + ":" + hex.EncodeToString(mac.Sum(nil))
}

func scriptInts(raw any, count int) ([]int64, error) {
	values, ok := raw.([]interface{})
	if !ok || len(values) != count {
		return nil, fmt.Errorf("unexpected guard script response: %#v", raw)
	}
	result := make([]int64, count)
	for i, value := range values {
		switch typed := value.(type) {
		case int64:
			result[i] = typed
		case string:
			parsed, err := strconv.ParseInt(typed, 10, 64)
			if err != nil {
				return nil, err
			}
			result[i] = parsed
		default:
			return nil, fmt.Errorf("unexpected guard script value: %#v", value)
		}
	}
	return result, nil
}

var (
	guardLogMu         sync.Mutex
	guardLogLast       time.Time
	guardLogSuppressed int
)

func logAuthGuardError(operation string, err error) {
	if err == nil {
		return
	}
	guardLogMu.Lock()
	defer guardLogMu.Unlock()
	now := time.Now()
	if !guardLogLast.IsZero() && now.Sub(guardLogLast) < time.Minute {
		guardLogSuppressed++
		return
	}
	suppressed := guardLogSuppressed
	guardLogSuppressed = 0
	guardLogLast = now
	if suppressed > 0 {
		fmt.Printf("auth guard: %s failed (failing open; %d similar errors suppressed): %v\n", operation, suppressed, err)
		return
	}
	fmt.Printf("auth guard: %s failed (failing open): %v\n", operation, err)
}

const reservePasswordAttemptScript = `
local now = tonumber(ARGV[3])
local threshold = tonumber(ARGV[1])
local retention = tonumber(ARGV[2])
local failures = tonumber(redis.call('HGET', KEYS[1], 'failures') or '0')
local inflight = tonumber(redis.call('HGET', KEYS[1], 'inflight') or '0')
local lockedUntil = tonumber(redis.call('HGET', KEYS[1], 'locked_until') or '0')
if lockedUntil > now then
  return {0, lockedUntil - now}
end
local total = failures + inflight
local allowed = false
if total < threshold then
  allowed = true
elseif failures >= threshold and inflight == 0 then
  allowed = true
end
if not allowed then
  return {0, 1000}
end
redis.call('HINCRBY', KEYS[1], 'inflight', 1)
redis.call('PEXPIRE', KEYS[1], retention)
return {1, 0}
`

const finishPasswordAttemptScript = `
local outcome = tonumber(ARGV[1])
local resetOnSuccess = tonumber(ARGV[2]) == 1
local threshold = tonumber(ARGV[3])
local baseDelay = tonumber(ARGV[4])
local maxDelay = tonumber(ARGV[5])
local retention = tonumber(ARGV[6])
local now = tonumber(ARGV[7])
local inflight = tonumber(redis.call('HGET', KEYS[1], 'inflight') or '0')
if inflight > 0 then
  redis.call('HINCRBY', KEYS[1], 'inflight', -1)
end
if outcome == 2 then
  local failures = redis.call('HINCRBY', KEYS[1], 'failures', 1)
  if failures >= threshold then
    local delay = baseDelay
    local exponent = failures - threshold
    for i = 1, exponent do
      if delay >= maxDelay then
        break
      end
      delay = delay * 2
      if delay > maxDelay then
        delay = maxDelay
        break
      end
    end
    redis.call('HSET', KEYS[1], 'locked_until', now + delay)
  end
elseif outcome == 1 and resetOnSuccess then
  redis.call('HSET', KEYS[1], 'failures', 0)
  redis.call('HDEL', KEYS[1], 'locked_until')
end
if redis.call('HLEN', KEYS[1]) == 0 then
  redis.call('DEL', KEYS[1])
else
  redis.call('PEXPIRE', KEYS[1], retention)
end
return 1
`

const windowAllowScript = `
local limit = tonumber(ARGV[1])
local window = tonumber(ARGV[2])
local count = tonumber(redis.call('GET', KEYS[1]) or '0')
if count >= limit then
  local retry = redis.call('PTTL', KEYS[1])
  if retry < 1 then
    retry = window
  end
  return {0, retry}
end
count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('PEXPIRE', KEYS[1], window)
end
return {1, 0}
`
