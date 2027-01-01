package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const (
	apiRateLimitKeyPrefix = "coverletter:api-rate:"
	apiRateLimitWindow    = time.Minute
)

type RateLimitTier string

const (
	RateLimitTierAuth   RateLimitTier = "auth"
	RateLimitTierRead   RateLimitTier = "read"
	RateLimitTierWrite  RateLimitTier = "write"
	RateLimitTierSearch RateLimitTier = "search"
	RateLimitTierAsync  RateLimitTier = "async"
)

type RateLimitConfig struct {
	AuthPerMinute   int
	ReadPerMinute   int
	WritePerMinute  int
	SearchPerMinute int
	AsyncPerMinute  int
	IPPerMinute     int
}

const (
	defaultRateLimitAuthPerMinute   = 30
	defaultRateLimitReadPerMinute   = 120
	defaultRateLimitWritePerMinute  = 60
	defaultRateLimitSearchPerMinute = 30
	defaultRateLimitAsyncPerMinute  = 20
	defaultRateLimitIPPerMinute     = 300
)

func resolvePositiveIntEnv(name string, fallback int) int {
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

func LoadRateLimitConfig() RateLimitConfig {
	return RateLimitConfig{
		AuthPerMinute:   resolvePositiveIntEnv("API_RATE_LIMIT_AUTH_PER_MINUTE", defaultRateLimitAuthPerMinute),
		ReadPerMinute:   resolvePositiveIntEnv("API_RATE_LIMIT_READ_PER_MINUTE", defaultRateLimitReadPerMinute),
		WritePerMinute:  resolvePositiveIntEnv("API_RATE_LIMIT_WRITE_PER_MINUTE", defaultRateLimitWritePerMinute),
		SearchPerMinute: resolvePositiveIntEnv("API_RATE_LIMIT_SEARCH_PER_MINUTE", defaultRateLimitSearchPerMinute),
		AsyncPerMinute:  resolvePositiveIntEnv("API_RATE_LIMIT_ASYNC_PER_MINUTE", defaultRateLimitAsyncPerMinute),
		IPPerMinute:     resolvePositiveIntEnv("API_RATE_LIMIT_IP_PER_MINUTE", defaultRateLimitIPPerMinute),
	}
}

type RateLimitDecision struct {
	Allowed    bool
	RetryAfter time.Duration
}

type APIRateLimiter interface {
	Allow(ctx context.Context, tier RateLimitTier, userID string, ip string) (RateLimitDecision, error)
}

type RedisAPIRateLimiter struct {
	client *redis.Client
	config RateLimitConfig
	secret []byte
}

func NewRedisAPIRateLimiter(client *redis.Client, config RateLimitConfig, secret []byte) *RedisAPIRateLimiter {
	return &RedisAPIRateLimiter{client: client, config: config, secret: secret}
}

func (l *RedisAPIRateLimiter) hashSubject(subject string) string {
	mac := hmac.New(sha256.New, l.secret)
	_, _ = mac.Write([]byte(subject))
	return hex.EncodeToString(mac.Sum(nil))
}

func (l *RedisAPIRateLimiter) tierLimit(tier RateLimitTier) int {
	switch tier {
	case RateLimitTierAuth:
		return l.config.AuthPerMinute
	case RateLimitTierWrite:
		return l.config.WritePerMinute
	case RateLimitTierSearch:
		return l.config.SearchPerMinute
	case RateLimitTierAsync:
		return l.config.AsyncPerMinute
	default:
		return l.config.ReadPerMinute
	}
}

var apiRateLimitScript = redis.NewScript(`
local limit1 = tonumber(ARGV[1])
local limit2 = tonumber(ARGV[2])
local window = tonumber(ARGV[3])

local count1 = tonumber(redis.call('GET', KEYS[1]) or '0')
if count1 >= limit1 then
  local ttl = redis.call('PTTL', KEYS[1])
  if ttl <= 0 then ttl = window end
  return {0, ttl}
end

if limit2 > 0 then
  local count2 = tonumber(redis.call('GET', KEYS[2]) or '0')
  if count2 >= limit2 then
    local ttl = redis.call('PTTL', KEYS[2])
    if ttl <= 0 then ttl = window end
    return {0, ttl}
  end
end

local new1 = redis.call('INCR', KEYS[1])
if new1 == 1 or redis.call('PTTL', KEYS[1]) <= 0 then
  redis.call('PEXPIRE', KEYS[1], window)
end
if limit2 > 0 then
  local new2 = redis.call('INCR', KEYS[2])
  if new2 == 1 or redis.call('PTTL', KEYS[2]) <= 0 then
    redis.call('PEXPIRE', KEYS[2], window)
  end
end
return {1, 0}
`)

func (l *RedisAPIRateLimiter) Allow(ctx context.Context, tier RateLimitTier, userID string, ip string) (RateLimitDecision, error) {
	if l == nil || l.client == nil {
		return RateLimitDecision{Allowed: true}, nil
	}
	tierLimit := l.tierLimit(tier)
	windowMs := apiRateLimitWindow.Milliseconds()
	ipKey := apiRateLimitKeyPrefix + string(tier) + ":ip:" + l.hashSubject("ip:"+ip)
	secondKey := ipKey
	secondLimit := 0
	if tier != RateLimitTierAuth && strings.TrimSpace(userID) != "" {
		ipKey = apiRateLimitKeyPrefix + "ip:" + l.hashSubject("ip:"+ip)
		secondKey = apiRateLimitKeyPrefix + string(tier) + ":user:" + l.hashSubject("user:"+userID)
		secondLimit = tierLimit
		tierLimit = l.config.IPPerMinute
	}
	raw, err := apiRateLimitScript.Run(
		ctx,
		l.client,
		[]string{ipKey, secondKey},
		tierLimit,
		secondLimit,
		windowMs,
	).Result()
	if err != nil {
		return RateLimitDecision{}, err
	}
	values, ok := raw.([]interface{})
	if !ok || len(values) < 2 {
		return RateLimitDecision{}, fmt.Errorf("unexpected API rate-limit response: %T", raw)
	}
	allowed := redisInt64(values[0]) == 1
	retryAfter := time.Duration(redisInt64(values[1])) * time.Millisecond
	return RateLimitDecision{Allowed: allowed, RetryAfter: retryAfter}, nil
}

func redisInt64(value interface{}) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case uint64:
		return int64(typed)
	case string:
		parsed, _ := strconv.ParseInt(typed, 10, 64)
		return parsed
	default:
		return 0
	}
}

func ClassifyRateLimitTier(c *gin.Context) RateLimitTier {
	if c == nil || c.Request == nil {
		return RateLimitTierRead
	}
	method := c.Request.Method
	path := c.Request.URL.Path
	if method == http.MethodPost {
		if path == "/api/login" || path == "/api/admin/login" || strings.HasPrefix(path, "/api/auth/otp/") {
			return RateLimitTierAuth
		}
		if path == "/api/crawls" ||
			path == "/api/settings/email/verification-code" ||
			(strings.HasPrefix(path, "/api/job-descriptions/") && (strings.HasSuffix(path, "/score") || strings.HasSuffix(path, "/check"))) {
			return RateLimitTierAsync
		}
		return RateLimitTierWrite
	}
	if method == http.MethodGet || method == http.MethodHead {
		if path == "/api/job-descriptions" && strings.TrimSpace(c.Query("search")) != "" {
			return RateLimitTierSearch
		}
		if path == "/api/job-preference-scores" {
			return RateLimitTierSearch
		}
		return RateLimitTierRead
	}
	if method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete {
		return RateLimitTierWrite
	}
	return RateLimitTierRead
}

func APIRateLimit(limiter APIRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limiter == nil {
			c.Next()
			return
		}
		userIDRaw, _ := c.Get("userId")
		userID, _ := userIDRaw.(string)
		tier := ClassifyRateLimitTier(c)
		decision, err := limiter.Allow(c.Request.Context(), tier, userID, ClientIP(c))
		if err != nil {
			log.Printf("api rate limiter error (failing open): %v", err)
			c.Next()
			return
		}
		if !decision.Allowed {
			seconds := int((decision.RetryAfter + time.Second - 1) / time.Second)
			if seconds < 1 {
				seconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(seconds))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error":               "Too many requests",
				"retry_after_seconds": seconds,
			})
			return
		}
		c.Next()
	}
}
