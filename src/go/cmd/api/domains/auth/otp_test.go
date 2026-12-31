package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"github.com/gin-gonic/gin"
)

type capturedEmailQueue struct {
	envelopes []emailqueue.EmailEnvelope
	fail      bool
}

func (q *capturedEmailQueue) Enqueue(_ context.Context, envelope emailqueue.EmailEnvelope) error {
	if q.fail {
		return errors.New("queue unavailable")
	}
	q.envelopes = append(q.envelopes, envelope)
	return nil
}

type otpTestEnv struct {
	server   interface{ FastForward(time.Duration) }
	queue    *capturedEmailQueue
	handlers *OTPHandlers
	seeded   []string
	seedErr  error
}

func newOTPTestEnv(t *testing.T, allowed string, baseURL string) *otpTestEnv {
	t.Helper()
	server, client := newOTPTestRedis(t)
	queue := &capturedEmailQueue{}
	handlers := NewOTPHandlers(NewRedisOTPStore(client), queue, []byte("jwt-secret"), allowed, baseURL, nil)
	codeSequence := 0
	handlers.generateCode = func() (string, error) {
		codeSequence++
		return fmt.Sprintf("%06d", 100000+codeSequence), nil
	}
	env := &otpTestEnv{server: server, queue: queue, handlers: handlers}
	handlers.seed = func(_ context.Context, sub string, email string) error {
		env.seeded = append(env.seeded, sub+":"+email)
		return env.seedErr
	}
	return env
}

func performOTPRequest(t *testing.T, handler gin.HandlerFunc, path string, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	ctx, recorder := apitesting.CreateGinTestContext(http.MethodPost, path, req)
	handler(ctx)
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return recorder.Code, payload
}

var (
	loginLinkPattern = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)
	loginCodePattern = regexp.MustCompile(`fallback code on the login page: ([0-9]{6})`)
)

func requestLoginEmail(t *testing.T, env *otpTestEnv, email string) (string, string) {
	t.Helper()
	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"`+email+`"}`)
	if status != http.StatusAccepted {
		t.Fatalf("request status %d: %#v", status, payload)
	}
	if len(env.queue.envelopes) == 0 {
		t.Fatal("no email enqueued")
	}
	envelope := env.queue.envelopes[len(env.queue.envelopes)-1]
	linkMatch := loginLinkPattern.FindStringSubmatch(envelope.Text)
	codeMatch := loginCodePattern.FindStringSubmatch(envelope.Text)
	if len(linkMatch) != 2 || len(codeMatch) != 2 {
		t.Fatalf("email body missing link/code: %q", envelope.Text)
	}
	return linkMatch[1], codeMatch[1]
}

func TestOTPRequestVerifyCodeAndBestEffortSeed(t *testing.T) {
	env := newOTPTestEnv(t, " Owner@Example.com ", "https://app.example.com/")
	env.seedErr = errors.New("mongo unavailable")
	token, code := requestLoginEmail(t, env, " OWNER@example.com ")
	envelope := env.queue.envelopes[0]
	if envelope.Type != "otp" || envelope.To != "owner@example.com" || !strings.HasPrefix(envelope.ID, "auth-login-otp-") {
		t.Fatalf("unexpected envelope: %+v", envelope)
	}
	if !strings.Contains(envelope.Text, "https://app.example.com/login/verify?token="+token) || !strings.Contains(envelope.Text, "10 minutes") {
		t.Fatalf("unexpected email text: %s", envelope.Text)
	}
	redisDump := env.server.(interface{ Dump() string }).Dump()
	for _, secret := range []string{"owner@example.com", code, token} {
		if strings.Contains(redisDump, secret) {
			t.Fatalf("Redis contains sensitive login value %q", secret)
		}
	}

	status, payload := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusOK {
		t.Fatalf("verify status %d: %#v", status, payload)
	}
	jwtToken, _ := payload["token"].(string)
	validateJWTToken(t, jwtToken, []byte("jwt-secret"), expectedSubForEmail("owner@example.com"))
	if len(env.seeded) != 1 || env.seeded[0] != expectedSubForEmail("owner@example.com")+":owner@example.com" {
		t.Fatalf("unexpected seed calls: %#v", env.seeded)
	}

	// Neither the code nor the link can be replayed after code verification.
	status, payload = performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusBadRequest || payload["error"] != invalidCodeMessage {
		t.Fatalf("replayed code: %d %#v", status, payload)
	}
	status, payload = performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":"`+token+`"}`)
	if status != http.StatusBadRequest || payload["error"] != invalidLinkMessage {
		t.Fatalf("link after code use: %d %#v", status, payload)
	}
}

func TestOTPVerifyLinkConsumesChallengeAndLink(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	token, code := requestLoginEmail(t, env, "owner@example.com")
	status, payload := performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":" `+token+` "}`)
	if status != http.StatusOK {
		t.Fatalf("verify link status %d: %#v", status, payload)
	}
	validateJWTToken(t, payload["token"].(string), []byte("jwt-secret"), expectedSubForEmail("owner@example.com"))
	if len(env.seeded) != 1 {
		t.Fatalf("expected seed, got %#v", env.seeded)
	}
	status, _ = performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":"`+token+`"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("replayed link status %d", status)
	}
	status, _ = performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("code after link use status %d", status)
	}
}

func TestOTPRequestAntiEnumerationCooldownAndHourlyLimit(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	status, allowedPayload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusAccepted {
		t.Fatalf("allowed request: %d %#v", status, allowedPayload)
	}
	if allowedPayload["resend_after_seconds"] != float64(60) || allowedPayload["expires_in_seconds"] != float64(600) {
		t.Fatalf("unexpected accepted payload: %#v", allowedPayload)
	}

	status, deniedPayload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"stranger@example.com"}`)
	if status != http.StatusAccepted {
		t.Fatalf("denied request: %d %#v", status, deniedPayload)
	}
	if len(deniedPayload) != len(allowedPayload) || deniedPayload["resend_after_seconds"] != float64(60) || deniedPayload["expires_in_seconds"] != float64(600) {
		t.Fatalf("denied response differs: %#v vs %#v", deniedPayload, allowedPayload)
	}
	if len(env.queue.envelopes) != 1 {
		t.Fatalf("non-allowlisted request enqueued mail: %d", len(env.queue.envelopes))
	}

	status, allowedCooldown := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusTooManyRequests || allowedCooldown["error"] != requestCooldownText || allowedCooldown["retry_after_seconds"] == nil {
		t.Fatalf("allowed cooldown: %d %#v", status, allowedCooldown)
	}
	status, deniedCooldown := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"stranger@example.com"}`)
	if status != http.StatusTooManyRequests || deniedCooldown["error"] != requestCooldownText || deniedCooldown["retry_after_seconds"] == nil {
		t.Fatalf("denied cooldown: %d %#v", status, deniedCooldown)
	}

	for i := 0; i < 4; i++ {
		env.server.FastForward(otpSendCooldownTTL + time.Second)
		status, _ = performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
		if status != http.StatusAccepted {
			t.Fatalf("request %d status %d", i+2, status)
		}
	}
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusTooManyRequests || payload["retry_after_seconds"] == nil {
		t.Fatalf("hourly cap: %d %#v", status, payload)
	}
}

func TestOTPRequestReplacementAndConfigValidation(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "ftp://invalid")
	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusInternalServerError || payload["error"] != "Configuration error" {
		t.Fatalf("invalid base URL: %d %#v", status, payload)
	}
	// The failed request must not consume cooldown or send count.
	env.handlers.appBaseURL = "https://app.example.com"
	oldToken, oldCode := requestLoginEmail(t, env, "owner@example.com")
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	newToken, _ := requestLoginEmail(t, env, "owner@example.com")
	if newToken == oldToken {
		t.Fatal("replacement generated the same link token")
	}
	status, _ = performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":"`+oldToken+`"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("superseded link status %d", status)
	}
	status, _ = performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+oldCode+`"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("superseded code status %d", status)
	}

	env.handlers.appBaseURL = "not-a-url"
	status, payload = performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"other@example.com"}`)
	if status != http.StatusAccepted {
		t.Fatalf("non-allowlisted bad config: %d %#v", status, payload)
	}
}

func TestOTPRequestEnqueueFailureRollsBack(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	env.queue.fail = true
	status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", `{"email":"owner@example.com"}`)
	if status != http.StatusServiceUnavailable || payload["error"] != serviceUnavailable {
		t.Fatalf("enqueue failure: %d %#v", status, payload)
	}
	env.queue.fail = false
	requestLoginEmail(t, env, "owner@example.com")
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	requestLoginEmail(t, env, "owner@example.com")
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	requestLoginEmail(t, env, "owner@example.com")
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	requestLoginEmail(t, env, "owner@example.com")
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	requestLoginEmail(t, env, "owner@example.com")
}

func TestOTPVerifyCodeAttemptsAndAllowListRecheck(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	_, code := requestLoginEmail(t, env, "owner@example.com")
	for i := 1; i <= 4; i++ {
		status, payload := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"000000"}`)
		if status != http.StatusBadRequest || payload["error"] != invalidCodeMessage {
			t.Fatalf("attempt %d: %d %#v", i, status, payload)
		}
	}
	if code == "000000" {
		t.Fatal("test needs a non-000000 generated code")
	}
	status, payload := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusOK {
		t.Fatalf("fifth attempt with correct code: %d %#v", status, payload)
	}

	// Four wrong attempts followed by a correct fifth attempt also succeeds.
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	_, code = requestLoginEmail(t, env, "owner@example.com")
	for i := 0; i < 4; i++ {
		performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"000000"}`)
	}
	status, payload = performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusOK {
		t.Fatalf("correct code on attempt five: %d %#v", status, payload)
	}

	// Exhaustion removes cooldown so a new email can be requested immediately.
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	requestLoginEmail(t, env, "owner@example.com")
	for i := 1; i <= 4; i++ {
		performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"000000"}`)
	}
	status, payload = performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"000000"}`)
	if status != http.StatusTooManyRequests || payload["error"] != tooManyAttemptsText {
		t.Fatalf("fifth wrong attempt: %d %#v", status, payload)
	}
	requestLoginEmail(t, env, "owner@example.com")
}

func TestOTPVerifyRechecksAllowListAndLinkMap(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	_, code := requestLoginEmail(t, env, "owner@example.com")
	delete(env.handlers.allowed, "owner@example.com")
	status, payload := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", `{"email":"owner@example.com","code":"`+code+`"}`)
	if status != http.StatusBadRequest || payload["error"] != invalidCodeMessage || len(env.seeded) != 0 {
		t.Fatalf("removed allowlist code verification: %d %#v seeds=%#v", status, payload, env.seeded)
	}

	delete(env.handlers.subToEmail, expectedSubForEmail("owner@example.com"))
	env.handlers.allowed["owner@example.com"] = struct{}{}
	env.server.FastForward(otpSendCooldownTTL + time.Second)
	token, _ := requestLoginEmail(t, env, "owner@example.com")
	status, payload = performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", `{"token":"`+token+`"}`)
	if status != http.StatusBadRequest || payload["error"] != invalidLinkMessage || len(env.seeded) != 0 {
		t.Fatalf("removed allowlist link verification: %d %#v seeds=%#v", status, payload, env.seeded)
	}
}

func TestOTPValidationAndStoreUnavailable(t *testing.T) {
	env := newOTPTestEnv(t, "owner@example.com", "https://app.example.com")
	for _, body := range []string{`{`, `{"email":"bad"}`, `{"email":""}`} {
		status, payload := performOTPRequest(t, env.handlers.Request, "/api/auth/otp/request", body)
		if status != http.StatusBadRequest || (payload["error"] != "Invalid request" && payload["error"] != "Invalid email address") {
			t.Fatalf("bad request %q: %d %#v", body, status, payload)
		}
	}
	for _, body := range []string{`{`, `{"token":""}`, `{"token":"` + strings.Repeat("a", 129) + `"}`, `{"token":"missing"}`} {
		status, payload := performOTPRequest(t, env.handlers.VerifyLink, "/api/auth/otp/verify-link", body)
		if status != http.StatusBadRequest || payload["error"] != invalidLinkMessage {
			t.Fatalf("bad link request %q: %d %#v", body, status, payload)
		}
	}
	for _, body := range []string{`{`, `{"email":"owner@example.com","code":"12345"}`, `{"email":"bad","code":"123456"}`} {
		status, _ := performOTPRequest(t, env.handlers.VerifyCode, "/api/auth/otp/verify", body)
		if status != http.StatusBadRequest {
			t.Fatalf("bad code request %q: %d", body, status)
		}
	}
}
