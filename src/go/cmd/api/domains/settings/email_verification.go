package settings

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	DefaultEmailQueueName = "emails_to_send"

	verificationCodeDigits          = 6
	verificationCodeTTL             = 10 * time.Minute
	verificationResendCooldown      = 60 * time.Second
	verificationHourlyWindow        = time.Hour
	maxVerificationSendsPerHour     = 5
	maxVerificationAttempts         = 5
	invalidVerificationCodeMessage  = "Invalid or expired verification code"
	tooManyVerificationAttemptsText = "Too many attempts. Request a new code."
)

type EmailEnvelope struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
}

type EmailQueue interface {
	Enqueue(ctx context.Context, envelope EmailEnvelope) error
}

type RedisEmailQueue struct {
	client    *redis.Client
	queueName string
}

func NewRedisEmailQueue(client *redis.Client, queueName string) *RedisEmailQueue {
	if strings.TrimSpace(queueName) == "" {
		queueName = DefaultEmailQueueName
	}
	return &RedisEmailQueue{client: client, queueName: queueName}
}

func (q *RedisEmailQueue) Enqueue(ctx context.Context, envelope EmailEnvelope) error {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return q.client.RPush(ctx, q.queueName, payload).Err()
}

type EmailVerificationHandlers struct {
	store               VerificationStore
	queue               EmailQueue
	macKey              []byte
	now                 func() time.Time
	generateCode        func() (string, error)
	generateChallengeID func() (string, error)
}

func NewEmailVerificationHandlers(store VerificationStore, queue EmailQueue, jwtSecret []byte) *EmailVerificationHandlers {
	return &EmailVerificationHandlers{
		store:               store,
		queue:               queue,
		macKey:              deriveVerificationKey(jwtSecret),
		now:                 time.Now,
		generateCode:        randomVerificationCode,
		generateChallengeID: randomChallengeID,
	}
}

// SendCode queues a verification code for the authenticated user's saved email.
func (h *EmailVerificationHandlers) SendCode(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}

	existing, found, err := loadSettings(settingsCollectionForUser(userID))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load settings"})
		return
	}
	if !found || existing.GetEmail() == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "Save an email address before requesting verification"})
		return
	}
	if existing.GetEmailVerified() {
		c.JSON(http.StatusConflict, gin.H{"error": "Email is already verified"})
		return
	}

	challengeID, err := h.generateChallengeID()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create verification code"})
		return
	}
	code, err := h.generateCode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create verification code"})
		return
	}

	emailDigest := h.emailDigest(userID, existing.GetEmail())
	challenge := VerificationChallenge{
		ID:          challengeID,
		EmailDigest: emailDigest,
		CodeMAC:     h.codeMAC(userID, challengeID, emailDigest, code),
	}

	reservation, err := h.store.BeginSend(c.Request.Context(), userID, challenge)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Email verification is temporarily unavailable"})
		return
	}
	if !reservation.Allowed {
		retryAfter := durationSeconds(reservation.RetryAfter)
		message := "Please wait before requesting another code"
		if reservation.Reason == sendLimitHourly {
			message = "Too many verification emails requested. Try again later"
		}
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error":                message,
			"retry_after_seconds":  retryAfter,
			"verification_pending": reservation.Pending,
		})
		return
	}

	envelope := buildVerificationEmail(challengeID, existing.GetEmail(), code)
	if err := h.queue.Enqueue(c.Request.Context(), envelope); err != nil {
		_ = h.store.RollbackSend(context.Background(), userID, challengeID)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Failed to queue verification email"})
		return
	}

	c.JSON(http.StatusAccepted, &models.EmailVerificationCodeResponse{
		ResendAfterSeconds:  int32(durationSeconds(verificationResendCooldown)),
		ExpiresInSeconds:    int32(durationSeconds(verificationCodeTTL)),
		VerificationPending: true,
	})
}

// VerifyCode checks the submitted code against the active challenge and marks
// the saved email verified only if that email has not changed.
func (h *EmailVerificationHandlers) VerifyCode(c *gin.Context) {
	userID, ok := authenticatedUserID(c)
	if !ok {
		return
	}

	var request models.VerifyEmailCodeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	code := strings.TrimSpace(request.GetCode())
	if !isSixDigitCode(code) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Code must be 6 digits"})
		return
	}

	collection := settingsCollectionForUser(userID)
	existing, found, err := loadSettings(collection)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to load settings"})
		return
	}
	if !found || existing.GetEmail() == "" {
		c.JSON(http.StatusConflict, gin.H{"error": "No email address saved"})
		return
	}
	if existing.GetEmailVerified() {
		c.JSON(http.StatusConflict, gin.H{"error": "Email is already verified"})
		return
	}

	attempt, err := h.store.ReserveAttempt(c.Request.Context(), userID)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Email verification is temporarily unavailable"})
		return
	}
	switch attempt.Status {
	case attemptStatusMissing:
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidVerificationCodeMessage})
		return
	case attemptStatusExhaust:
		c.JSON(http.StatusTooManyRequests, gin.H{"error": tooManyVerificationAttemptsText})
		return
	case attemptStatusOK:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidVerificationCodeMessage})
		return
	}

	currentDigest := h.emailDigest(userID, existing.GetEmail())
	if !hmac.Equal([]byte(attempt.EmailDigest), []byte(currentDigest)) {
		h.deleteChallengeQuietly(userID, attempt.ChallengeID)
		c.JSON(http.StatusConflict, gin.H{"error": "Email address changed. Request a new code."})
		return
	}

	expectedMAC := h.codeMAC(userID, attempt.ChallengeID, currentDigest, code)
	if !hmac.Equal([]byte(attempt.CodeMAC), []byte(expectedMAC)) {
		if attempt.Attempts >= maxVerificationAttempts {
			h.deleteChallengeQuietly(userID, attempt.ChallengeID)
			c.JSON(http.StatusTooManyRequests, gin.H{"error": tooManyVerificationAttemptsText})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": invalidVerificationCodeMessage})
		return
	}

	now := timestamppb.New(h.now().UTC())
	result, err := collection.UpdateOne(
		context.Background(),
		bson.M{
			"_id":            settingsDocumentID,
			"email":          existing.GetEmail(),
			"email_verified": false,
		},
		bson.M{
			"$set": bson.M{
				"email_verified":    true,
				"email_verified_at": now,
				"updated_at":        now,
			},
		},
	)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to verify email"})
		return
	}
	if result == nil || result.MatchedCount == 0 {
		h.deleteChallengeQuietly(userID, attempt.ChallengeID)
		latest, latestFound, loadErr := loadSettings(collection)
		if loadErr == nil && latestFound && latest.GetEmail() != existing.GetEmail() {
			c.JSON(http.StatusConflict, gin.H{"error": "Email address changed. Request a new code."})
			return
		}
		if loadErr == nil && latestFound && latest.GetEmailVerified() {
			c.JSON(http.StatusConflict, gin.H{"error": "Email is already verified"})
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": "Email could not be verified. Request a new code."})
		return
	}

	h.deleteChallengeQuietly(userID, attempt.ChallengeID)

	updated := &models.UserSettings{
		Email:           existing.GetEmail(),
		EmailVerified:   true,
		EmailVerifiedAt: now,
		CreatedAt:       existing.GetCreatedAt(),
		UpdatedAt:       now,
	}
	c.JSON(http.StatusOK, settingsResponse(updated))
}

func (h *EmailVerificationHandlers) emailDigest(userID string, email string) string {
	return h.keyedDigest("email", userID, email)
}

func (h *EmailVerificationHandlers) codeMAC(userID string, challengeID string, emailDigest string, code string) string {
	return h.keyedDigest("code", userID, challengeID, emailDigest, code)
}

func (h *EmailVerificationHandlers) keyedDigest(parts ...string) string {
	mac := hmac.New(sha256.New, h.macKey)
	for index, part := range parts {
		if index > 0 {
			_, _ = mac.Write([]byte{0})
		}
		_, _ = mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *EmailVerificationHandlers) deleteChallengeQuietly(userID string, challengeID string) {
	if challengeID == "" {
		return
	}
	_ = h.store.DeleteChallenge(context.Background(), userID, challengeID)
}

func deriveVerificationKey(jwtSecret []byte) []byte {
	mac := hmac.New(sha256.New, jwtSecret)
	_, _ = mac.Write([]byte("coverletter/email-verification/v1"))
	return mac.Sum(nil)
}

func randomVerificationCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", value.Int64()), nil
}

func randomChallengeID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func isSixDigitCode(code string) bool {
	if len(code) != verificationCodeDigits {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func durationSeconds(duration time.Duration) int {
	seconds := int((duration + time.Second - 1) / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

func buildVerificationEmail(challengeID string, recipient string, code string) EmailEnvelope {
	text := fmt.Sprintf(
		"Your verification code for The Curator is %s.\n\n"+
			"Enter this code in Settings to verify your email address. "+
			"The code expires in %d minutes.\n\n"+
			"If you did not request this code, you can ignore this email.",
		code,
		int(verificationCodeTTL/time.Minute),
	)
	html := fmt.Sprintf(
		"<p>Your verification code for The Curator is <strong>%s</strong>.</p>"+
			"<p>Enter this code in Settings to verify your email address. "+
			"The code expires in %d minutes.</p>"+
			"<p>If you did not request this code, you can ignore this email.</p>",
		code,
		int(verificationCodeTTL/time.Minute),
	)

	return EmailEnvelope{
		ID:      "email-verification-" + challengeID,
		Type:    "otp",
		To:      recipient,
		Subject: "Verify your email address",
		HTML:    html,
		Text:    text,
	}
}
