package settings

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	verificationKeyPrefix = "coverletter:email-verification:"
	attemptStatusOK       = "ok"
	attemptStatusMissing  = "missing"
	attemptStatusExhaust  = "exhausted"
	sendLimitCooldown     = "cooldown"
	sendLimitHourly       = "limit"
	sendLimitDaily        = "daily_limit"
	sendLimitTargetCool   = "target_cooldown"
	sendLimitTargetDaily  = "target_daily_limit"

	defaultVerificationUserDailyLimit   = 10
	defaultVerificationTargetCooldown   = 5 * time.Minute
	defaultVerificationTargetDailyLimit = 3
	verificationDailyWindow             = 24 * time.Hour
)

func resolvePositiveIntSettingEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func resolveVerificationUserDailyLimit() int {
	return resolvePositiveIntSettingEnv("EMAIL_VERIFICATION_USER_DAILY_LIMIT", defaultVerificationUserDailyLimit)
}

func resolveVerificationTargetCooldown() time.Duration {
	return time.Duration(resolvePositiveIntSettingEnv("EMAIL_VERIFICATION_TARGET_COOLDOWN_SECONDS", int(defaultVerificationTargetCooldown/time.Second))) * time.Second
}

func resolveVerificationTargetDailyLimit() int {
	return resolvePositiveIntSettingEnv("EMAIL_VERIFICATION_TARGET_DAILY_LIMIT", defaultVerificationTargetDailyLimit)
}

type VerificationChallenge struct {
	ID           string
	EmailDigest  string
	TargetDigest string
	CodeMAC      string
}

type SendReservation struct {
	Allowed    bool
	Reason     string
	RetryAfter time.Duration
	Pending    bool
}

type AttemptReservation struct {
	Status      string
	ChallengeID string
	EmailDigest string
	CodeMAC     string
	Attempts    int
}

type VerificationStore interface {
	BeginSend(ctx context.Context, userID string, challenge VerificationChallenge) (SendReservation, error)
	RollbackSend(ctx context.Context, userID string, challengeID string, targetDigest string) error
	ReserveAttempt(ctx context.Context, userID string) (AttemptReservation, error)
	DeleteChallenge(ctx context.Context, userID string, challengeID string) error
}

type RedisVerificationStore struct {
	client *redis.Client
}

func NewRedisVerificationStore(client *redis.Client) *RedisVerificationStore {
	return &RedisVerificationStore{client: client}
}

func (s *RedisVerificationStore) BeginSend(ctx context.Context, userID string, challenge VerificationChallenge) (SendReservation, error) {
	raw, err := s.client.Eval(
		ctx,
		beginSendScript,
		[]string{
			challengeKey(userID),
			cooldownKey(userID),
			hourlySendsKey(userID),
			dailySendsKey(userID),
			targetCooldownKey(challenge.TargetDigest),
			targetDailySendsKey(challenge.TargetDigest),
		},
		challenge.ID,
		challenge.EmailDigest,
		challenge.CodeMAC,
		durationMilliseconds(verificationResendCooldown),
		durationMilliseconds(verificationCodeTTL),
		durationMilliseconds(verificationHourlyWindow),
		maxVerificationSendsPerHour,
		durationMilliseconds(verificationDailyWindow),
		resolveVerificationUserDailyLimit(),
		durationMilliseconds(resolveVerificationTargetCooldown()),
		resolveVerificationTargetDailyLimit(),
	).Result()
	if err != nil {
		return SendReservation{}, err
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 4 {
		return SendReservation{}, fmt.Errorf("unexpected begin-send result %T", raw)
	}

	allowed := redisInt64(values[0]) == 1
	reason, _ := values[1].(string)
	retryAfter := time.Duration(redisInt64(values[2])) * time.Second
	pending := redisInt64(values[3]) == 1

	return SendReservation{
		Allowed:    allowed,
		Reason:     reason,
		RetryAfter: retryAfter,
		Pending:    pending,
	}, nil
}

func (s *RedisVerificationStore) RollbackSend(ctx context.Context, userID string, challengeID string, targetDigest string) error {
	_, err := s.client.Eval(
		ctx,
		rollbackSendScript,
		[]string{
			challengeKey(userID),
			cooldownKey(userID),
			hourlySendsKey(userID),
			dailySendsKey(userID),
			targetCooldownKey(targetDigest),
			targetDailySendsKey(targetDigest),
		},
		challengeID,
	).Result()
	return err
}

func (s *RedisVerificationStore) ReserveAttempt(ctx context.Context, userID string) (AttemptReservation, error) {
	raw, err := s.client.Eval(
		ctx,
		reserveAttemptScript,
		[]string{challengeKey(userID), cooldownKey(userID)},
		maxVerificationAttempts,
	).Result()
	if err != nil {
		return AttemptReservation{}, err
	}

	values, ok := raw.([]interface{})
	if !ok || len(values) < 5 {
		return AttemptReservation{}, fmt.Errorf("unexpected reserve-attempt result %T", raw)
	}

	status, _ := values[0].(string)
	challengeID, _ := values[1].(string)
	emailDigest, _ := values[2].(string)
	codeMAC, _ := values[3].(string)

	return AttemptReservation{
		Status:      status,
		ChallengeID: challengeID,
		EmailDigest: emailDigest,
		CodeMAC:     codeMAC,
		Attempts:    int(redisInt64(values[4])),
	}, nil
}

func (s *RedisVerificationStore) DeleteChallenge(ctx context.Context, userID string, challengeID string) error {
	_, err := s.client.Eval(
		ctx,
		deleteChallengeScript,
		[]string{challengeKey(userID), cooldownKey(userID)},
		challengeID,
	).Result()
	return err
}

func challengeKey(userID string) string {
	return verificationKeyPrefix + "challenge:" + userID
}

func cooldownKey(userID string) string {
	return verificationKeyPrefix + "cooldown:" + userID
}

func hourlySendsKey(userID string) string {
	return verificationKeyPrefix + "sends:" + userID
}

func dailySendsKey(userID string) string {
	return verificationKeyPrefix + "daily:" + userID
}

func targetCooldownKey(targetDigest string) string {
	return verificationKeyPrefix + "target-cooldown:" + targetDigest
}

func targetDailySendsKey(targetDigest string) string {
	return verificationKeyPrefix + "target-daily:" + targetDigest
}

func durationMilliseconds(duration time.Duration) int64 {
	return duration.Milliseconds()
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

const beginSendScript = `
local cooldownTTL = redis.call('PTTL', KEYS[2])
local pending = 0
if redis.call('EXISTS', KEYS[1]) == 1 then
  pending = 1
end

if cooldownTTL > 0 then
  return {0, 'cooldown', math.ceil(cooldownTTL / 1000), pending}
end

local hourlyCount = tonumber(redis.call('GET', KEYS[3]) or '0')
local hourlyLimit = tonumber(ARGV[7])
if hourlyCount >= hourlyLimit then
  local ttl = redis.call('PTTL', KEYS[3])
  local retryAfter = math.ceil(tonumber(ARGV[6]) / 1000)
  if ttl > 0 then retryAfter = math.ceil(ttl / 1000) end
  return {0, 'limit', retryAfter, pending}
end

local dailyLimit = tonumber(ARGV[9])
local dailyCount = tonumber(redis.call('GET', KEYS[4]) or '0')
if dailyCount >= dailyLimit then
  local ttl = redis.call('PTTL', KEYS[4])
  local retryAfter = math.ceil(tonumber(ARGV[8]) / 1000)
  if ttl > 0 then retryAfter = math.ceil(ttl / 1000) end
  return {0, 'daily_limit', retryAfter, pending}
end

local targetCooldownTTL = redis.call('PTTL', KEYS[5])
if targetCooldownTTL > 0 then
  return {0, 'target_cooldown', math.ceil(targetCooldownTTL / 1000), pending}
end

local targetDailyLimit = tonumber(ARGV[11])
local targetDailyCount = tonumber(redis.call('GET', KEYS[6]) or '0')
if targetDailyCount >= targetDailyLimit then
  local ttl = redis.call('PTTL', KEYS[6])
  local retryAfter = math.ceil(tonumber(ARGV[8]) / 1000)
  if ttl > 0 then retryAfter = math.ceil(ttl / 1000) end
  return {0, 'target_daily_limit', retryAfter, pending}
end

redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1],
  'challenge_id', ARGV[1],
  'email_digest', ARGV[2],
  'code_mac', ARGV[3],
  'attempts', 0)
redis.call('PEXPIRE', KEYS[1], ARGV[5])
redis.call('SET', KEYS[2], ARGV[1], 'PX', ARGV[4])

local newHourly = redis.call('INCR', KEYS[3])
if newHourly == 1 then redis.call('PEXPIRE', KEYS[3], ARGV[6]) end
local newDaily = redis.call('INCR', KEYS[4])
if newDaily == 1 then redis.call('PEXPIRE', KEYS[4], ARGV[8]) end

redis.call('SET', KEYS[5], ARGV[1], 'PX', ARGV[10])
local newTargetDaily = redis.call('INCR', KEYS[6])
if newTargetDaily == 1 then redis.call('PEXPIRE', KEYS[6], ARGV[8]) end

return {1, 'ok', math.ceil(tonumber(ARGV[4]) / 1000), 1}
`

const rollbackSendScript = `
if redis.call('GET', KEYS[2]) ~= ARGV[1] then
  return 0
end

if redis.call('HGET', KEYS[1], 'challenge_id') == ARGV[1] then
  redis.call('DEL', KEYS[1])
end
redis.call('DEL', KEYS[2])

local function decrementCounter(key)
  local count = tonumber(redis.call('GET', key) or '0')
  if count > 0 then
    count = redis.call('DECR', key)
  end
  if count <= 0 then
    redis.call('DEL', key)
  end
end

decrementCounter(KEYS[3])
decrementCounter(KEYS[4])
decrementCounter(KEYS[6])
if redis.call('GET', KEYS[5]) == ARGV[1] then
  redis.call('DEL', KEYS[5])
end

return 1
`

const reserveAttemptScript = `
local values = redis.call('HMGET', KEYS[1], 'challenge_id', 'email_digest', 'code_mac', 'attempts')
if not values[1] then
  return {'missing', '', '', '', 0}
end

local attempts = tonumber(values[4]) or 0
local limit = tonumber(ARGV[1])
if attempts >= limit then
  redis.call('DEL', KEYS[1])
  if redis.call('GET', KEYS[2]) == values[1] then
    redis.call('DEL', KEYS[2])
  end
  return {'exhausted', values[1], values[2] or '', values[3] or '', attempts}
end

attempts = attempts + 1
redis.call('HSET', KEYS[1], 'attempts', attempts)
return {'ok', values[1], values[2] or '', values[3] or '', attempts}
`

const deleteChallengeScript = `
if redis.call('HGET', KEYS[1], 'challenge_id') ~= ARGV[1] then
  return 0
end

redis.call('DEL', KEYS[1])
if redis.call('GET', KEYS[2]) == ARGV[1] then
  redis.call('DEL', KEYS[2])
end
return 1
`
