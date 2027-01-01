package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

func rateLimitTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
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

func testRateConfig() RateLimitConfig {
	return RateLimitConfig{
		AuthPerMinute:   2,
		ReadPerMinute:   2,
		WritePerMinute:  2,
		SearchPerMinute: 1,
		AsyncPerMinute:  1,
		IPPerMinute:     3,
	}
}

func TestLoadRateLimitConfigDefaultsAndOverrides(t *testing.T) {
	for _, name := range []string{
		"API_RATE_LIMIT_AUTH_PER_MINUTE",
		"API_RATE_LIMIT_READ_PER_MINUTE",
		"API_RATE_LIMIT_WRITE_PER_MINUTE",
		"API_RATE_LIMIT_SEARCH_PER_MINUTE",
		"API_RATE_LIMIT_ASYNC_PER_MINUTE",
		"API_RATE_LIMIT_IP_PER_MINUTE",
	} {
		t.Setenv(name, "")
	}
	cfg := LoadRateLimitConfig()
	if cfg.AuthPerMinute != 30 || cfg.ReadPerMinute != 120 || cfg.WritePerMinute != 60 || cfg.SearchPerMinute != 30 || cfg.AsyncPerMinute != 20 || cfg.IPPerMinute != 300 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	t.Setenv("API_RATE_LIMIT_AUTH_PER_MINUTE", "5")
	t.Setenv("API_RATE_LIMIT_READ_PER_MINUTE", "6")
	t.Setenv("API_RATE_LIMIT_WRITE_PER_MINUTE", "7")
	t.Setenv("API_RATE_LIMIT_SEARCH_PER_MINUTE", "8")
	t.Setenv("API_RATE_LIMIT_ASYNC_PER_MINUTE", "9")
	t.Setenv("API_RATE_LIMIT_IP_PER_MINUTE", "10")
	cfg = LoadRateLimitConfig()
	if cfg.AuthPerMinute != 5 || cfg.ReadPerMinute != 6 || cfg.WritePerMinute != 7 || cfg.SearchPerMinute != 8 || cfg.AsyncPerMinute != 9 || cfg.IPPerMinute != 10 {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	t.Setenv("API_RATE_LIMIT_AUTH_PER_MINUTE", "0")
	t.Setenv("API_RATE_LIMIT_READ_PER_MINUTE", "bad")
	cfg = LoadRateLimitConfig()
	if cfg.AuthPerMinute != 30 || cfg.ReadPerMinute != 120 {
		t.Fatalf("expected fallback defaults, got %+v", cfg)
	}
}

func TestRedisAPIRateLimiterAuthIPWindowAndReset(t *testing.T) {
	server, client := rateLimitTestRedis(t)
	limiter := NewRedisAPIRateLimiter(client, testRateConfig(), []byte("secret"))
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		decision, err := limiter.Allow(ctx, RateLimitTierAuth, "", "203.0.113.10")
		if err != nil || !decision.Allowed {
			t.Fatalf("expected auth allow %d, got %#v err=%v", i, decision, err)
		}
	}
	denied, err := limiter.Allow(ctx, RateLimitTierAuth, "", "203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	if denied.Allowed || denied.RetryAfter <= 0 || denied.RetryAfter > time.Minute {
		t.Fatalf("expected auth denial, got %#v", denied)
	}
	other, err := limiter.Allow(ctx, RateLimitTierAuth, "", "203.0.113.11")
	if err != nil || !other.Allowed {
		t.Fatalf("expected independent IP allow, got %#v err=%v", other, err)
	}
	server.FastForward(time.Minute + time.Second)
	after, err := limiter.Allow(ctx, RateLimitTierAuth, "", "203.0.113.10")
	if err != nil || !after.Allowed {
		t.Fatalf("expected allow after window reset, got %#v err=%v", after, err)
	}
}

func TestRedisAPIRateLimiterPerUserAndPerIPSafetyCap(t *testing.T) {
	_, client := rateLimitTestRedis(t)
	limiter := NewRedisAPIRateLimiter(client, testRateConfig(), []byte("secret"))
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		decision, err := limiter.Allow(ctx, RateLimitTierRead, "user-a", "198.51.100.5")
		if err != nil || !decision.Allowed {
			t.Fatalf("expected user-a allow %d, got %#v err=%v", i, decision, err)
		}
	}
	userDenied, err := limiter.Allow(ctx, RateLimitTierRead, "user-a", "198.51.100.5")
	if err != nil || userDenied.Allowed {
		t.Fatalf("expected user denial, got %#v err=%v", userDenied, err)
	}
	// IP counter is at 2 after user-a; user-b gets one request (IP reaches 3),
	// then the broad per-IP safety cap denies the next.
	firstB, err := limiter.Allow(ctx, RateLimitTierRead, "user-b", "198.51.100.5")
	if err != nil || !firstB.Allowed {
		t.Fatalf("expected first user-b allow, got %#v err=%v", firstB, err)
	}
	ipDenied, err := limiter.Allow(ctx, RateLimitTierRead, "user-b", "198.51.100.5")
	if err != nil || ipDenied.Allowed {
		t.Fatalf("expected per-IP safety denial, got %#v err=%v", ipDenied, err)
	}
	otherIP, err := limiter.Allow(ctx, RateLimitTierRead, "user-b", "198.51.100.6")
	if err != nil || !otherIP.Allowed {
		t.Fatalf("expected independent IP allow, got %#v err=%v", otherIP, err)
	}
}

func TestClassifyRateLimitTier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		method string
		path   string
		query  string
		want   RateLimitTier
	}{
		{http.MethodPost, "/api/login", "", RateLimitTierAuth},
		{http.MethodPost, "/api/admin/login", "", RateLimitTierAuth},
		{http.MethodPost, "/api/auth/otp/request", "", RateLimitTierAuth},
		{http.MethodPost, "/api/auth/otp/verify", "", RateLimitTierAuth},
		{http.MethodPost, "/api/crawls", "", RateLimitTierAsync},
		{http.MethodPost, "/api/job-descriptions/abc/score", "", RateLimitTierAsync},
		{http.MethodPost, "/api/job-descriptions/abc/check", "", RateLimitTierAsync},
		{http.MethodPost, "/api/settings/email/verification-code", "", RateLimitTierAsync},
		{http.MethodGet, "/api/job-descriptions", "search=go", RateLimitTierSearch},
		{http.MethodGet, "/api/job-descriptions", "", RateLimitTierRead},
		{http.MethodGet, "/api/job-preference-scores", "", RateLimitTierSearch},
		{http.MethodGet, "/api/identities", "", RateLimitTierRead},
		{http.MethodPut, "/api/settings/email", "", RateLimitTierWrite},
		{http.MethodDelete, "/api/job-alerts/abc", "", RateLimitTierWrite},
		{http.MethodPost, "/api/job-alerts", "", RateLimitTierWrite},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path+"?"+tc.query, func(t *testing.T) {
			target := tc.path
			if tc.query != "" {
				target += "?" + tc.query
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(tc.method, target, nil)
			if got := ClassifyRateLimitTier(c); got != tc.want {
				t.Fatalf("expected %s, got %s", tc.want, got)
			}
		})
	}
}

type fakeAPIRateLimiter struct {
	decision RateLimitDecision
	err      error
	tier     RateLimitTier
	userID   string
	ip       string
	calls    int
}

func (f *fakeAPIRateLimiter) Allow(_ context.Context, tier RateLimitTier, userID string, ip string) (RateLimitDecision, error) {
	f.calls++
	f.tier = tier
	f.userID = userID
	f.ip = ip
	return f.decision, f.err
}

func TestAPIRateLimitMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handlerCalled := false
	limiter := &fakeAPIRateLimiter{decision: RateLimitDecision{Allowed: false, RetryAfter: 1500 * time.Millisecond}}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-User") != "" {
			c.Set("userId", c.GetHeader("X-User"))
		}
		c.Next()
	})
	router.POST("/api/crawls", APIRateLimit(limiter), func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusAccepted)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/crawls", nil)
	req.RemoteAddr = "203.0.113.9:1234"
	req.Header.Set("X-User", "user-1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || handlerCalled {
		t.Fatalf("expected 429 without handler, code=%d called=%v", rec.Code, handlerCalled)
	}
	if rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("expected ceil Retry-After=2, got %q", rec.Header().Get("Retry-After"))
	}
	if limiter.tier != RateLimitTierAsync || limiter.userID != "user-1" || limiter.ip != "203.0.113.9" {
		t.Fatalf("unexpected limiter args: %+v", limiter)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload["retry_after_seconds"] != float64(2) {
		t.Fatalf("unexpected body: %s err=%v", rec.Body.String(), err)
	}
}

func TestAPIRateLimitMiddlewareFailsOpenOnRedisError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handlerCalled := false
	limiter := &fakeAPIRateLimiter{err: errors.New("redis down")}
	router := gin.New()
	router.GET("/api/identities", APIRateLimit(limiter), func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/identities", nil))
	if rec.Code != http.StatusOK || !handlerCalled {
		t.Fatalf("expected fail-open 200, code=%d called=%v", rec.Code, handlerCalled)
	}
}

func TestRateLimiterKeyHidesRawIPAndUser(t *testing.T) {
	_, client := rateLimitTestRedis(t)
	limiter := NewRedisAPIRateLimiter(client, testRateConfig(), []byte("secret"))
	if _, err := limiter.Allow(context.Background(), RateLimitTierAuth, "", "203.0.113.10"); err != nil {
		t.Fatal(err)
	}
	keys, err := client.Keys(context.Background(), apiRateLimitKeyPrefix+"*").Result()
	if err != nil || len(keys) != 1 {
		t.Fatalf("expected one rate-limit key, got %v err=%v", keys, err)
	}
	if strings.Contains(keys[0], "203.0.113.10") {
		t.Fatalf("raw IP leaked in redis key: %q", keys[0])
	}
	ttl, _ := client.PTTL(context.Background(), keys[0]).Result()
	if ttl <= 0 || ttl > time.Minute {
		t.Fatalf("expected positive <=1m TTL, got %v", ttl)
	}
}
