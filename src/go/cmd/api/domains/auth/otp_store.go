package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	otpKeyPrefix       = "coverletter:auth-otp:"
	otpReasonCooldown  = "cooldown"
	otpReasonLimit     = "limit"
	otpReasonConfig    = "config"
	otpAttemptOK       = "ok"
	otpAttemptMissing  = "missing"
	otpAttemptExhaust  = "exhausted"
	otpSendCooldownTTL = 60 * time.Second
	otpHourlyWindow    = time.Hour
	otpChallengeTTL    = 10 * time.Minute
	otpMaxSends        = 5
	otpMaxAttempts     = 5
)

type OTPChallenge struct {
	ID              string
	EmailDigest     string
	Sub             string
	CodeMAC         string
	LinkTokenDigest string
}

type OTPBeginResult struct {
	Allowed    bool
	Reason     string
	RetryAfter time.Duration
}

type OTPAttempt struct {
	Status          string
	ChallengeID     string
	EmailDigest     string
	Sub             string
	CodeMAC         string
	LinkTokenDigest string
	Attempts        int
}

type OTPStore interface {
	BeginSend(ctx context.Context, challenge OTPChallenge, allowlisted bool, configValid bool) (OTPBeginResult, error)
	RollbackSend(ctx context.Context, challenge OTPChallenge) error
	ReserveAttempt(ctx context.Context, emailDigest string) (OTPAttempt, error)
	ExhaustChallenge(ctx context.Context, emailDigest string, challengeID string) error
	ConsumeCode(ctx context.Context, emailDigest string, challengeID string) (bool, error)
	RedeemLink(ctx context.Context, linkTokenDigest string) (string, bool, error)
}

type RedisOTPStore struct {
	client *redis.Client
}

func NewRedisOTPStore(client *redis.Client) *RedisOTPStore {
	return &RedisOTPStore{client: client}
}

func (s *RedisOTPStore) BeginSend(ctx context.Context, challenge OTPChallenge, allowlisted bool, configValid bool) (OTPBeginResult, error) {
	raw, err := s.client.Eval(
		ctx,
		beginOTPSendScript,
		[]string{
			otpKeyPrefix + "challenge:" + challenge.EmailDigest,
			otpKeyPrefix + "cooldown:" + challenge.EmailDigest,
			otpKeyPrefix + "sends:" + challenge.EmailDigest,
		},
		challenge.ID,
		challenge.EmailDigest,
		challenge.Sub,
		challenge.CodeMAC,
		challenge.LinkTokenDigest,
		boolInt(allowlisted),
		boolInt(configValid),
		otpSendCooldownTTL.Milliseconds(),
		otpChallengeTTL.Milliseconds(),
		otpHourlyWindow.Milliseconds(),
		otpMaxSends,
		otpKeyPrefix,
	).Result()
	if err != nil {
		return OTPBeginResult{}, err
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 3 {
		return OTPBeginResult{}, fmt.Errorf("unexpected begin OTP send result %T", raw)
	}
	return OTPBeginResult{
		Allowed:    redisInt64(values[0]) == 1,
		Reason:     redisString(values[1]),
		RetryAfter: time.Duration(redisInt64(values[2])) * time.Second,
	}, nil
}

func (s *RedisOTPStore) RollbackSend(ctx context.Context, challenge OTPChallenge) error {
	_, err := s.client.Eval(
		ctx,
		rollbackOTPSendScript,
		[]string{
			otpKeyPrefix + "challenge:" + challenge.EmailDigest,
			otpKeyPrefix + "cooldown:" + challenge.EmailDigest,
			otpKeyPrefix + "sends:" + challenge.EmailDigest,
		},
		challenge.ID,
		challenge.EmailDigest,
		otpKeyPrefix,
	).Result()
	return err
}

func (s *RedisOTPStore) ReserveAttempt(ctx context.Context, emailDigest string) (OTPAttempt, error) {
	raw, err := s.client.Eval(
		ctx,
		reserveOTPAttemptScript,
		[]string{
			otpKeyPrefix + "challenge:" + emailDigest,
			otpKeyPrefix + "cooldown:" + emailDigest,
		},
		otpMaxAttempts,
		otpKeyPrefix,
		emailDigest,
	).Result()
	if err != nil {
		return OTPAttempt{}, err
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return OTPAttempt{}, fmt.Errorf("unexpected reserve OTP attempt result %T", raw)
	}
	attempt := OTPAttempt{
		Status:      redisString(values[0]),
		ChallengeID: redisString(values[1]),
	}
	if attempt.Status != otpAttemptOK {
		return attempt, nil
	}
	if len(values) < 7 {
		return OTPAttempt{}, fmt.Errorf("truncated reserve OTP attempt result")
	}
	attempt.EmailDigest = redisString(values[2])
	attempt.Sub = redisString(values[3])
	attempt.CodeMAC = redisString(values[4])
	attempt.LinkTokenDigest = redisString(values[5])
	attempt.Attempts = int(redisInt64(values[6]))
	return attempt, nil
}

func (s *RedisOTPStore) ExhaustChallenge(ctx context.Context, emailDigest string, challengeID string) error {
	_, err := s.client.Eval(
		ctx,
		exhaustOTPChallengeScript,
		[]string{
			otpKeyPrefix + "challenge:" + emailDigest,
			otpKeyPrefix + "cooldown:" + emailDigest,
		},
		challengeID,
		emailDigest,
		otpKeyPrefix,
	).Result()
	return err
}

func (s *RedisOTPStore) ConsumeCode(ctx context.Context, emailDigest string, challengeID string) (bool, error) {
	raw, err := s.client.Eval(
		ctx,
		consumeOTPCodeScript,
		[]string{
			otpKeyPrefix + "challenge:" + emailDigest,
			otpKeyPrefix + "cooldown:" + emailDigest,
		},
		challengeID,
		emailDigest,
		otpKeyPrefix,
	).Result()
	if err != nil {
		return false, err
	}
	return redisInt64(raw) == 1, nil
}

func (s *RedisOTPStore) RedeemLink(ctx context.Context, linkTokenDigest string) (string, bool, error) {
	raw, err := s.client.Eval(
		ctx,
		redeemOTPLinkScript,
		[]string{otpKeyPrefix + "link:" + linkTokenDigest},
		linkTokenDigest,
		otpKeyPrefix,
	).Result()
	if err != nil {
		return "", false, err
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return "", false, fmt.Errorf("unexpected redeem OTP link result %T", raw)
	}
	if redisString(values[0]) != otpAttemptOK {
		return "", false, nil
	}
	sub := redisString(values[1])
	return sub, sub != "", nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func redisString(value interface{}) string {
	text, _ := value.(string)
	return text
}

func redisInt64(value interface{}) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case string:
		var parsed int64
		_, _ = fmt.Sscan(typed, &parsed)
		return parsed
	default:
		return 0
	}
}

const beginOTPSendScript = `
local cooldownTTL = redis.call('PTTL', KEYS[2])
if cooldownTTL > 0 then
  return {0, 'cooldown', math.ceil(cooldownTTL / 1000)}
end

local count = tonumber(redis.call('GET', KEYS[3]) or '0')
local limit = tonumber(ARGV[11])
if count >= limit then
  local retryAfter = math.ceil(tonumber(ARGV[10]) / 1000)
  local hourlyTTL = redis.call('PTTL', KEYS[3])
  if hourlyTTL > 0 then
    retryAfter = math.ceil(hourlyTTL / 1000)
  end
  return {0, 'limit', retryAfter}
end

local allowlisted = ARGV[6] == '1'
if allowlisted then
  if ARGV[7] ~= '1' then
    return {0, 'config', 0}
  end
  local oldLink = redis.call('HGET', KEYS[1], 'link_token_digest')
  if oldLink and oldLink ~= '' then
    redis.call('DEL', ARGV[12] .. 'link:' .. oldLink)
  end
  redis.call('DEL', KEYS[1])
  redis.call('HSET', KEYS[1],
    'challenge_id', ARGV[1],
    'sub', ARGV[3],
    'code_mac', ARGV[4],
    'link_token_digest', ARGV[5],
    'attempts', 0)
  redis.call('PEXPIRE', KEYS[1], ARGV[9])
  redis.call('SET', ARGV[12] .. 'link:' .. ARGV[5], ARGV[2] .. ':' .. ARGV[1], 'PX', ARGV[9])
  redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[8])
else
  redis.call('SET', KEYS[2], 'not-allowed', 'PX', ARGV[8])
end

local newCount = redis.call('INCR', KEYS[3])
if newCount == 1 then
  redis.call('PEXPIRE', KEYS[3], ARGV[10])
end

return {1, 'ok', math.ceil(tonumber(ARGV[8]) / 1000)}
`

const rollbackOTPSendScript = `
if redis.call('GET', KEYS[2]) ~= ARGV[1] then
  return 0
end

local linkDigest = redis.call('HGET', KEYS[1], 'link_token_digest')
if linkDigest and linkDigest ~= '' then
  local linkKey = ARGV[3] .. 'link:' .. linkDigest
  if redis.call('GET', linkKey) == ARGV[2] .. ':' .. ARGV[1] then
    redis.call('DEL', linkKey)
  end
end
if redis.call('HGET', KEYS[1], 'challenge_id') == ARGV[1] then
  redis.call('DEL', KEYS[1])
end
redis.call('DEL', KEYS[2])

local count = tonumber(redis.call('GET', KEYS[3]) or '0')
if count > 0 then
  count = redis.call('DECR', KEYS[3])
end
if count <= 0 then
  redis.call('DEL', KEYS[3])
end
return 1
`

const reserveOTPAttemptScript = `
local values = redis.call('HMGET', KEYS[1],
  'challenge_id', 'code_mac', 'sub', 'link_token_digest', 'attempts')
if not values[1] then
  return {'missing', ''}
end

local attempts = tonumber(values[5]) or 0
if attempts >= tonumber(ARGV[1]) then
  local linkKey = ARGV[2] .. 'link:' .. (values[4] or '')
  if values[4] and values[4] ~= '' and redis.call('GET', linkKey) == ARGV[3] .. ':' .. values[1] then
    redis.call('DEL', linkKey)
  end
  redis.call('DEL', KEYS[1])
  if redis.call('GET', KEYS[2]) == values[1] then
    redis.call('DEL', KEYS[2])
  end
  return {'exhausted', values[1]}
end

attempts = attempts + 1
redis.call('HSET', KEYS[1], 'attempts', attempts)
return {'ok', values[1], ARGV[3], values[3], values[2], values[4], attempts}
`

const exhaustOTPChallengeScript = `
if redis.call('HGET', KEYS[1], 'challenge_id') ~= ARGV[1] then
  return 0
end

local linkDigest = redis.call('HGET', KEYS[1], 'link_token_digest')
if linkDigest and linkDigest ~= '' then
  local linkKey = ARGV[3] .. 'link:' .. linkDigest
  if redis.call('GET', linkKey) == ARGV[2] .. ':' .. ARGV[1] then
    redis.call('DEL', linkKey)
  end
end
redis.call('DEL', KEYS[1])
if redis.call('GET', KEYS[2]) == ARGV[1] then
  redis.call('DEL', KEYS[2])
end
return 1
`

const consumeOTPCodeScript = `
if redis.call('HGET', KEYS[1], 'challenge_id') ~= ARGV[1] then
  return 0
end

local linkDigest = redis.call('HGET', KEYS[1], 'link_token_digest')
if linkDigest and linkDigest ~= '' then
  local linkKey = ARGV[3] .. 'link:' .. linkDigest
  if redis.call('GET', linkKey) == ARGV[2] .. ':' .. ARGV[1] then
    redis.call('DEL', linkKey)
  end
end
redis.call('DEL', KEYS[1])
if redis.call('GET', KEYS[2]) == ARGV[1] then
  redis.call('DEL', KEYS[2])
end
return 1
`

const redeemOTPLinkScript = `
local value = redis.call('GET', KEYS[1])
if not value then
  return {'invalid', ''}
end

local separator = string.find(value, ':', 1, true)
if not separator then
  redis.call('DEL', KEYS[1])
  return {'invalid', ''}
end
local emailDigest = string.sub(value, 1, separator - 1)
local challengeID = string.sub(value, separator + 1)
local challengeKey = ARGV[2] .. 'challenge:' .. emailDigest

local values = redis.call('HMGET', challengeKey,
  'challenge_id', 'link_token_digest', 'sub')
if values[1] ~= challengeID or values[2] ~= ARGV[1] or not values[3] or values[3] == '' then
  redis.call('DEL', KEYS[1])
  return {'invalid', ''}
end

redis.call('DEL', challengeKey)
redis.call('DEL', KEYS[1])
local cooldownKey = ARGV[2] .. 'cooldown:' .. emailDigest
if redis.call('GET', cooldownKey) == challengeID then
  redis.call('DEL', cooldownKey)
end
return {'ok', values[3]}
`
