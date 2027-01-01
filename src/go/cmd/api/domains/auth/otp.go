package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	stdhtml "html"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/internal/authutil"
	"github.com/fabrizio2210/cover_letter/src/go/internal/emailqueue"
	"github.com/gin-gonic/gin"
)

const (
	otpCodeDigits        = 6
	maxLinkTokenLength   = 128
	invalidCodeMessage   = "Invalid or expired sign-in code"
	tooManyAttemptsText  = "Too many attempts. Request a new sign-in email."
	invalidLinkMessage   = "Invalid or expired sign-in link"
	serviceUnavailable   = "Authentication service temporarily unavailable"
	requestCooldownText  = "Please wait before requesting another sign-in email"
	tooManyRequestsText  = "Too many requests. Try again later."
	otpEmailSubject      = "Your sign-in link for The Curator"
	otpKeyDerivationText = "coverletter-auth-login-otp-v1"
)

type OTPHandlers struct {
	store        OTPStore
	queue        emailqueue.Queue
	jwtSecret    []byte
	macKey       []byte
	allowed      map[string]struct{}
	subToEmail   map[string]string
	appBaseURL   string
	now          func() time.Time
	generateCode func() (string, error)
	generateID   func() (string, error)
	generateLink func() (string, error)
	seed         func(context.Context, string, string) error
	guard        WindowLimiter
	clientIP     func(*gin.Context) string
}

func NewOTPHandlers(store OTPStore, queue emailqueue.Queue, jwtSecret []byte, allowedEmails string, appBaseURL string, guards ...WindowLimiter) *OTPHandlers {
	var guard WindowLimiter
	if len(guards) > 0 {
		guard = guards[0]
	}
	allowed := make(map[string]struct{})
	subToEmail := make(map[string]string)
	for _, entry := range strings.Split(allowedEmails, ",") {
		email, ok := authutil.NormalizeEmail(entry)
		if !ok {
			continue
		}
		allowed[email] = struct{}{}
		subToEmail[authutil.UserID(email)] = email
	}

	handlers := &OTPHandlers{
		store:        store,
		queue:        queue,
		jwtSecret:    jwtSecret,
		macKey:       deriveOTPKey(jwtSecret),
		allowed:      allowed,
		subToEmail:   subToEmail,
		appBaseURL:   appBaseURL,
		now:          time.Now,
		generateCode: randomOTPCode,
		generateID:   randomOTPChallengeID,
		generateLink: randomOTPLinkToken,
		guard:        guard,
		clientIP:     middleware.ClientIP,
	}
	handlers.seed = func(ctx context.Context, sub string, email string) error {
		return seedVerifiedEmail(ctx, sub, email, handlers.now())
	}
	return handlers
}

func (h *OTPHandlers) Request(c *gin.Context) {
	var request models.AuthOTPRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		if middleware.RespondBindError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if !h.allowOTPIP(c, "otp-request-ip", otpRequestIPPolicy) {
		return
	}
	email, valid := authutil.NormalizeEmail(request.GetEmail())
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid email address"})
		return
	}

	emailDigest := h.emailDigest(email)
	_, allowlisted := h.allowed[email]
	challenge := OTPChallenge{EmailDigest: emailDigest, Sub: authutil.UserID(email)}
	var code string
	var linkToken string
	var err error
	if allowlisted {
		if challenge.ID, err = h.generateID(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
			return
		}
		if code, err = h.generateCode(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
			return
		}
		if linkToken, err = h.generateLink(); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
			return
		}
		challenge.CodeMAC = h.codeMAC(challenge.Sub, challenge.ID, code)
		challenge.LinkTokenDigest = h.linkDigest(linkToken)
	}

	baseURL, configValid := normalizeAppBaseURL(h.appBaseURL)
	result, err := h.store.BeginSend(c.Request.Context(), challenge, allowlisted, configValid)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		return
	}
	if !result.Allowed {
		switch result.Reason {
		case otpReasonCooldown, otpReasonLimit:
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error":               requestCooldownText,
				"retry_after_seconds": durationSecondsOTP(result.RetryAfter),
			})
		case otpReasonConfig:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Configuration error"})
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		}
		return
	}

	if allowlisted {
		link := baseURL + "/login/verify?token=" + url.QueryEscape(linkToken)
		envelope := buildLoginEmail(challenge.ID, email, link, code)
		if err := h.queue.Enqueue(c.Request.Context(), envelope); err != nil {
			_ = h.store.RollbackSend(context.Background(), challenge)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
			return
		}
	}

	c.JSON(http.StatusAccepted, models.AuthOTPRequestResponse{
		ResendAfterSeconds: int32(durationSecondsOTP(otpSendCooldownTTL)),
		ExpiresInSeconds:   int32(durationSecondsOTP(otpChallengeTTL)),
	})
}

func (h *OTPHandlers) VerifyCode(c *gin.Context) {
	var request models.AuthOTPVerifyCodeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		if middleware.RespondBindError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if !h.allowOTPIP(c, "otp-verify-code-ip", otpVerifyIPPolicy) {
		return
	}
	email, valid := authutil.NormalizeEmail(request.GetEmail())
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid email address"})
		return
	}
	code := strings.TrimSpace(request.GetCode())
	if !isOTPCode(code) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}

	attempt, err := h.store.ReserveAttempt(c.Request.Context(), h.emailDigest(email))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		return
	}
	switch attempt.Status {
	case otpAttemptMissing:
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidCodeMessage})
		return
	case otpAttemptExhaust:
		c.JSON(http.StatusTooManyRequests, gin.H{"error": tooManyAttemptsText})
		return
	case otpAttemptOK:
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		return
	}

	_, allowlisted := h.allowed[email]
	expectedMAC := h.codeMAC(attempt.Sub, attempt.ChallengeID, code)
	codeMatches := subtleEqual(attempt.CodeMAC, expectedMAC)
	if !allowlisted || !codeMatches {
		if attempt.Attempts >= otpMaxAttempts {
			if err := h.store.ExhaustChallenge(c.Request.Context(), h.emailDigest(email), attempt.ChallengeID); err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
				return
			}
			c.JSON(http.StatusTooManyRequests, gin.H{"error": tooManyAttemptsText})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidCodeMessage})
		return
	}

	consumed, err := h.store.ConsumeCode(c.Request.Context(), h.emailDigest(email), attempt.ChallengeID)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		return
	}
	if !consumed {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidCodeMessage})
		return
	}

	h.seedBestEffort(c.Request.Context(), attempt.Sub, email)
	token, err := signUserTokenForSub(h.jwtSecret, attempt.Sub, h.now())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Token error"})
		return
	}
	c.JSON(http.StatusOK, models.AuthTokenResponse{Token: token})
}

func (h *OTPHandlers) VerifyLink(c *gin.Context) {
	var request models.AuthOTPVerifyLinkRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		if middleware.RespondBindError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidLinkMessage})
		return
	}
	if !h.allowOTPIP(c, "otp-verify-link-ip", otpVerifyIPPolicy) {
		return
	}
	token := strings.TrimSpace(request.GetToken())
	if token == "" || len(token) > maxLinkTokenLength {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidLinkMessage})
		return
	}

	sub, redeemed, err := h.store.RedeemLink(c.Request.Context(), h.linkDigest(token))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": serviceUnavailable})
		return
	}
	if !redeemed {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidLinkMessage})
		return
	}
	email, allowed := h.subToEmail[sub]
	if !allowed {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidLinkMessage})
		return
	}

	h.seedBestEffort(c.Request.Context(), sub, email)
	jwtToken, err := signUserTokenForSub(h.jwtSecret, sub, h.now())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Token error"})
		return
	}
	c.JSON(http.StatusOK, models.AuthTokenResponse{Token: jwtToken})
}

var (
	otpRequestIPPolicy = WindowPolicy{Limit: otpRequestIPLimit, Window: otpRequestIPWindow}
	otpVerifyIPPolicy  = WindowPolicy{Limit: otpVerifyIPLimit, Window: otpVerifyIPWindow}
)

func (h *OTPHandlers) allowOTPIP(c *gin.Context, scope string, policy WindowPolicy) bool {
	if h.guard == nil {
		return true
	}
	decision, err := h.guard.Allow(c.Request.Context(), scope, h.clientIP(c), policy)
	if err != nil {
		logAuthGuardError("otp per-IP rate limit", err)
		return true
	}
	if decision.Allowed {
		return true
	}
	seconds := durationSecondsOTP(decision.RetryAfter)
	c.Header("Retry-After", fmt.Sprintf("%d", seconds))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":               tooManyRequestsText,
		"retry_after_seconds": seconds,
	})
	return false
}

func (h *OTPHandlers) seedBestEffort(ctx context.Context, sub string, email string) {
	if err := h.seed(ctx, sub, email); err != nil {
		log.Printf("auth: could not seed verified email in user settings: %v", err)
	}
}

func (h *OTPHandlers) emailDigest(email string) string {
	return keyedOTPValue(h.macKey, "email", email)
}

func (h *OTPHandlers) linkDigest(token string) string {
	return keyedOTPValue(h.macKey, "link", token)
}

func (h *OTPHandlers) codeMAC(sub string, challengeID string, code string) string {
	return keyedOTPValue(h.macKey, "code", sub, challengeID, code)
}

func keyedOTPValue(key []byte, parts ...string) string {
	mac := hmac.New(sha256.New, key)
	for index, part := range parts {
		if index > 0 {
			_, _ = mac.Write([]byte{0})
		}
		_, _ = mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func deriveOTPKey(jwtSecret []byte) []byte {
	mac := hmac.New(sha256.New, jwtSecret)
	_, _ = mac.Write([]byte(otpKeyDerivationText))
	return mac.Sum(nil)
}

func normalizeAppBaseURL(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.User != nil {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	return strings.TrimRight(trimmed, "/"), true
}

func randomOTPCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", value.Int64()), nil
}

func randomOTPChallengeID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func randomOTPLinkToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func isOTPCode(code string) bool {
	if len(code) != otpCodeDigits {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func subtleEqual(left string, right string) bool {
	return hmac.Equal([]byte(left), []byte(right))
}

func durationSecondsOTP(duration time.Duration) int {
	seconds := int((duration + time.Second - 1) / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

func buildLoginEmail(challengeID string, recipient string, link string, code string) emailqueue.EmailEnvelope {
	escapedLink := stdhtml.EscapeString(link)
	escapedCode := stdhtml.EscapeString(code)
	minutes := int(otpChallengeTTL / time.Minute)
	text := fmt.Sprintf(
		"Sign in to The Curator using this one-click link:\n%s\n\n"+
			"If you prefer, enter this fallback code on the login page: %s\n\n"+
			"The link and code expire in %d minutes and can be used once.\n\n"+
			"If you did not request this email, you can ignore it.",
		link, code, minutes,
	)
	html := fmt.Sprintf(
		"<p>Sign in to The Curator with one click:</p>"+
			"<p><a href=\"%s\" style=\"display:inline-block;padding:12px 20px;background:#1f2937;color:#ffffff;text-decoration:none;border-radius:6px\">Sign in to The Curator</a></p>"+
			"<p>Or use this fallback code on the login page: <strong>%s</strong></p>"+
			"<p>The link and code expire in %d minutes and can be used once.</p>"+
			"<p>If you did not request this email, you can ignore it.</p>",
		escapedLink, escapedCode, minutes,
	)
	return emailqueue.EmailEnvelope{
		ID:      "auth-login-otp-" + challengeID,
		Type:    "otp",
		To:      recipient,
		Subject: otpEmailSubject,
		HTML:    html,
		Text:    text,
	}
}
