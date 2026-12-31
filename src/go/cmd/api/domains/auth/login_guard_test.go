package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/gin-gonic/gin"
)

func performPasswordLogin(t *testing.T, handler gin.HandlerFunc, path string, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	ctx, recorder := apitesting.CreateGinTestContext(http.MethodPost, path, req)
	handler(ctx)
	var payload map[string]any
	if recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
		}
	}
	return recorder, payload
}

func fixedClientIP(ip string) func(*gin.Context) string {
	return func(*gin.Context) string { return ip }
}

func TestLoginLocksAccountAfterFailuresAndRejectsCorrectPassword(t *testing.T) {
	_, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	setAuthUsersJSONForTest(t, ptrString(`{"owner@example.com":"correct-password"}`))
	handler := loginHandler([]byte("jwt-secret"), guard, fixedClientIP("203.0.113.10"))

	for i := 0; i < loginAccountFailureThreshold; i++ {
		recorder, _ := performPasswordLogin(t, handler, "/api/login", `{"email":"owner@example.com","password":"wrong"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status %d", i+1, recorder.Code)
		}
	}
	recorder, payload := performPasswordLogin(t, handler, "/api/login", `{"email":"owner@example.com","password":"correct-password"}`)
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d: %#v", recorder.Code, payload)
	}
	if recorder.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
	if payload["retry_after_seconds"] == nil || payload["error"] != tooManyLoginAttempts {
		t.Fatalf("unexpected lockout payload: %#v", payload)
	}
}

func TestLoginGuardFailsOpenWhenRedisUnavailable(t *testing.T) {
	server, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	server.Close()
	setAuthUsersJSONForTest(t, ptrString(`{"owner@example.com":"correct-password"}`))
	handler := loginHandler([]byte("jwt-secret"), guard, fixedClientIP("203.0.113.10"))

	recorder, payload := performPasswordLogin(t, handler, "/api/login", `{"email":"owner@example.com","password":"correct-password"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected fail-open success, got %d: %#v", recorder.Code, payload)
	}
	recorder, _ = performPasswordLogin(t, handler, "/api/login", `{"email":"owner@example.com","password":"wrong"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password must still fail with 401, got %d", recorder.Code)
	}
}

func TestAdminLoginLocksAfterFailuresAndRejectsCorrectPassword(t *testing.T) {
	_, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	setAdminPasswordForTest(t, ptrString("correct-password"))
	handler := adminLoginHandler([]byte("admin-jwt-secret"), guard, fixedClientIP("203.0.113.10"))

	for i := 0; i < adminIPFailureThreshold; i++ {
		recorder, _ := performPasswordLogin(t, handler, "/api/admin/login", `{"password":"wrong"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status %d", i+1, recorder.Code)
		}
	}
	recorder, payload := performPasswordLogin(t, handler, "/api/admin/login", `{"password":"correct-password"}`)
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d: %#v", recorder.Code, payload)
	}
	if recorder.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
}

func TestAdminLoginGlobalLockoutSpansIPs(t *testing.T) {
	_, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	setAdminPasswordForTest(t, ptrString("correct-password"))
	currentIP := ""
	handler := adminLoginHandler([]byte("admin-jwt-secret"), guard, func(*gin.Context) string { return currentIP })

	for ipIndex := 0; ipIndex < adminGlobalFailureThreshold/adminIPFailureThreshold; ipIndex++ {
		currentIP = "203.0.113." + strconv.Itoa(10+ipIndex)
		for i := 0; i < adminIPFailureThreshold; i++ {
			recorder, _ := performPasswordLogin(t, handler, "/api/admin/login", `{"password":"wrong"}`)
			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("ip %s failure %d status %d", currentIP, i+1, recorder.Code)
			}
		}
	}
	currentIP = "203.0.113.200"
	recorder, payload := performPasswordLogin(t, handler, "/api/admin/login", `{"password":"correct-password"}`)
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected global 429, got %d: %#v", recorder.Code, payload)
	}
}

func TestAdminLoginGuardFailsOpenWhenRedisUnavailable(t *testing.T) {
	server, client := newOTPTestRedis(t)
	guard := NewRedisAuthGuard(client, []byte("guard-secret-key"))
	server.Close()
	setAdminPasswordForTest(t, ptrString("correct-password"))
	handler := adminLoginHandler([]byte("admin-jwt-secret"), guard, fixedClientIP("203.0.113.10"))

	recorder, payload := performPasswordLogin(t, handler, "/api/admin/login", `{"password":"correct-password"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected fail-open success, got %d: %#v", recorder.Code, payload)
	}
	recorder, _ = performPasswordLogin(t, handler, "/api/admin/login", `{"password":"wrong"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password must still fail with 401, got %d", recorder.Code)
	}
}

func TestConstantTimePasswordEqual(t *testing.T) {
	if !constantTimePasswordEqual("secret", "secret") {
		t.Fatal("equal passwords should match")
	}
	if constantTimePasswordEqual("secret", "secret-longer") || constantTimePasswordEqual("", "secret") {
		t.Fatal("different passwords must not match")
	}
}

type testWindowLimiter struct {
	calls    []string
	decision WindowDecision
	err      error
}

func (l *testWindowLimiter) Allow(_ context.Context, scope string, _ string, _ WindowPolicy) (WindowDecision, error) {
	l.calls = append(l.calls, scope)
	return l.decision, l.err
}

func TestOTPPerIPGuardFailsOpenOnRedisError(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	env.handlers.guard = &testWindowLimiter{err: errors.New("redis down")}
	env.handlers.clientIP = fixedClientIP("203.0.113.10")

	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusAccepted {
		t.Fatalf("expected fail-open 202, got %d: %#v", status, payload)
	}
}

func TestOTPPerIPGuardRejectsBeforeCreatingChallengeKeys(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	limiter := &testWindowLimiter{decision: WindowDecision{Allowed: false, RetryAfter: 42 * time.Second}}
	env.handlers.guard = limiter
	env.handlers.clientIP = fixedClientIP("203.0.113.10")

	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d: %#v", status, payload)
	}
	if len(env.queue.envelopes) != 0 {
		t.Fatal("rate-limited request enqueued an email")
	}
	if strings.Contains(env.server.(interface{ Dump() string }).Dump(), "coverletter:auth-otp:") {
		t.Fatal("rate-limited request created OTP Redis keys")
	}
	if len(limiter.calls) != 1 || limiter.calls[0] != "otp-request-ip" {
		t.Fatalf("unexpected limiter calls: %#v", limiter.calls)
	}
}

func TestOTPPerIPGuardAppliesToVerifyEndpoints(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	limiter := &testWindowLimiter{decision: WindowDecision{Allowed: false, RetryAfter: 5 * time.Second}}
	env.handlers.guard = limiter
	env.handlers.clientIP = fixedClientIP("203.0.113.10")

	status, _ := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"123456"}`)
	if status != http.StatusTooManyRequests {
		t.Fatalf("verify code expected 429, got %d", status)
	}
	status, _ = performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":"abc"}`)
	if status != http.StatusTooManyRequests {
		t.Fatalf("verify link expected 429, got %d", status)
	}
	if len(limiter.calls) != 2 || limiter.calls[0] != "otp-verify-code-ip" || limiter.calls[1] != "otp-verify-link-ip" {
		t.Fatalf("unexpected limiter calls: %#v", limiter.calls)
	}
}

func TestLockoutRetryAfterIsRoundedUp(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writePasswordLockout(c, 1500*time.Millisecond)
	if recorder.Code != http.StatusTooManyRequests || recorder.Header().Get("Retry-After") != strconv.Itoa(2) {
		t.Fatalf("unexpected response: code=%d retry=%q", recorder.Code, recorder.Header().Get("Retry-After"))
	}
}

type completionErrorGuard struct{}

func (completionErrorGuard) Reserve(_ context.Context, checks []PasswordCheck) (PasswordReservation, AttemptDecision, error) {
	return PasswordReservation{checks: checks}, AttemptDecision{Allowed: true}, nil
}

func (completionErrorGuard) Finish(context.Context, PasswordReservation, string) error {
	return errors.New("redis unavailable during completion")
}

func TestLoginAndAdminGuardCompletionErrorsDoNotChangeAuthResult(t *testing.T) {
	setAuthUsersJSONForTest(t, ptrString(`{"owner@example.com":"correct-password"}`))
	setAdminPasswordForTest(t, ptrString("correct-password"))
	login := loginHandler([]byte("jwt-secret"), completionErrorGuard{}, fixedClientIP("203.0.113.10"))
	admin := adminLoginHandler([]byte("admin-jwt-secret"), completionErrorGuard{}, fixedClientIP("203.0.113.10"))

	recorder, _ := performPasswordLogin(t, login, "/api/login", `{"email":"owner@example.com","password":"correct-password"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("login completion error changed success to %d", recorder.Code)
	}
	recorder, _ = performPasswordLogin(t, login, "/api/login", `{"email":"owner@example.com","password":"wrong"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("login completion error changed failure to %d", recorder.Code)
	}
	recorder, _ = performPasswordLogin(t, admin, "/api/admin/login", `{"password":"correct-password"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("admin completion error changed success to %d", recorder.Code)
	}
	recorder, _ = performPasswordLogin(t, admin, "/api/admin/login", `{"password":"wrong"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("admin completion error changed failure to %d", recorder.Code)
	}
}
