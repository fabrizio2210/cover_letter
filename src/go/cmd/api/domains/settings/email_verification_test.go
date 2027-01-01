package settings

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeEmailQueue struct {
	envelopes []EmailEnvelope
	err       error
}

func (f *fakeEmailQueue) Enqueue(_ context.Context, envelope EmailEnvelope) error {
	if f.err != nil {
		return f.err
	}
	f.envelopes = append(f.envelopes, envelope)
	return nil
}

type fakeVerificationStore struct {
	now              func() time.Time
	challenge        *VerificationChallenge
	attempts         int
	cooldownUntil    time.Time
	sends            int
	windowStart      time.Time
	dailySends       int
	dailyWindowStart time.Time
	targetCooldown   map[string]time.Time
	targetDaily      map[string]int
	targetDailyStart map[string]time.Time

	beginErr      error
	reserveErr    error
	rollbackErr   error
	deleteErr     error
	beginCalls    int
	reserveCalls  int
	rollbackCalls int
	deleteCalls   int
	afterReserve  func()
}

func newFakeVerificationStore(now time.Time) *fakeVerificationStore {
	return &fakeVerificationStore{
		now:              func() time.Time { return now },
		targetCooldown:   map[string]time.Time{},
		targetDaily:      map[string]int{},
		targetDailyStart: map[string]time.Time{},
	}
}

func (f *fakeVerificationStore) BeginSend(_ context.Context, _ string, challenge VerificationChallenge) (SendReservation, error) {
	f.beginCalls++
	if f.beginErr != nil {
		return SendReservation{}, f.beginErr
	}

	now := f.now()
	pending := f.challenge != nil
	if f.cooldownUntil.After(now) {
		return SendReservation{
			Allowed:    false,
			Reason:     sendLimitCooldown,
			RetryAfter: f.cooldownUntil.Sub(now),
			Pending:    pending,
		}, nil
	}
	if !f.windowStart.IsZero() && now.Sub(f.windowStart) >= verificationHourlyWindow {
		f.sends = 0
		f.windowStart = time.Time{}
	}
	if f.sends >= maxVerificationSendsPerHour {
		return SendReservation{
			Allowed:    false,
			Reason:     sendLimitHourly,
			RetryAfter: f.windowStart.Add(verificationHourlyWindow).Sub(now),
			Pending:    pending,
		}, nil
	}

	if !f.dailyWindowStart.IsZero() && now.Sub(f.dailyWindowStart) >= verificationDailyWindow {
		f.dailySends = 0
		f.dailyWindowStart = time.Time{}
	}
	if f.dailySends >= resolveVerificationUserDailyLimit() {
		return SendReservation{
			Allowed:    false,
			Reason:     sendLimitDaily,
			RetryAfter: f.dailyWindowStart.Add(verificationDailyWindow).Sub(now),
			Pending:    pending,
		}, nil
	}

	targetDigest := challenge.TargetDigest
	if until := f.targetCooldown[targetDigest]; until.After(now) {
		return SendReservation{
			Allowed:    false,
			Reason:     sendLimitTargetCool,
			RetryAfter: until.Sub(now),
			Pending:    pending,
		}, nil
	}
	if start := f.targetDailyStart[targetDigest]; !start.IsZero() && now.Sub(start) >= verificationDailyWindow {
		f.targetDaily[targetDigest] = 0
		delete(f.targetDailyStart, targetDigest)
	}
	if f.targetDaily[targetDigest] >= resolveVerificationTargetDailyLimit() {
		retryAfter := verificationDailyWindow
		if start := f.targetDailyStart[targetDigest]; !start.IsZero() {
			retryAfter = start.Add(verificationDailyWindow).Sub(now)
		}
		return SendReservation{
			Allowed:    false,
			Reason:     sendLimitTargetDaily,
			RetryAfter: retryAfter,
			Pending:    pending,
		}, nil
	}

	challengeCopy := challenge
	f.challenge = &challengeCopy
	f.attempts = 0
	f.cooldownUntil = now.Add(verificationResendCooldown)
	if f.sends == 0 {
		f.windowStart = now
	}
	f.sends++
	if f.dailySends == 0 {
		f.dailyWindowStart = now
	}
	f.dailySends++
	f.targetCooldown[targetDigest] = now.Add(resolveVerificationTargetCooldown())
	if f.targetDailyStart[targetDigest].IsZero() {
		f.targetDailyStart[targetDigest] = now
	}
	f.targetDaily[targetDigest]++

	return SendReservation{
		Allowed:    true,
		Reason:     "ok",
		RetryAfter: verificationResendCooldown,
		Pending:    true,
	}, nil
}

func (f *fakeVerificationStore) RollbackSend(_ context.Context, _ string, challengeID string, targetDigest string) error {
	f.rollbackCalls++
	if f.rollbackErr != nil {
		return f.rollbackErr
	}
	if f.challenge != nil && f.challenge.ID == challengeID {
		if targetDigest == "" {
			targetDigest = f.challenge.TargetDigest
		}
		f.challenge = nil
		f.cooldownUntil = time.Time{}
		if f.sends > 0 {
			f.sends--
		}
		if f.dailySends > 0 {
			f.dailySends--
		}
		if f.targetDaily[targetDigest] > 0 {
			f.targetDaily[targetDigest]--
		}
		delete(f.targetCooldown, targetDigest)
	}
	return nil
}

func (f *fakeVerificationStore) ReserveAttempt(_ context.Context, _ string) (AttemptReservation, error) {
	f.reserveCalls++
	if f.reserveErr != nil {
		return AttemptReservation{}, f.reserveErr
	}
	if f.challenge == nil {
		return AttemptReservation{Status: attemptStatusMissing}, nil
	}
	if f.attempts >= maxVerificationAttempts {
		challengeID := f.challenge.ID
		f.challenge = nil
		f.cooldownUntil = time.Time{}
		return AttemptReservation{Status: attemptStatusExhaust, ChallengeID: challengeID, Attempts: f.attempts}, nil
	}
	f.attempts++
	challenge := *f.challenge
	reservation := AttemptReservation{
		Status:      attemptStatusOK,
		ChallengeID: challenge.ID,
		EmailDigest: challenge.EmailDigest,
		CodeMAC:     challenge.CodeMAC,
		Attempts:    f.attempts,
	}
	if f.afterReserve != nil {
		f.afterReserve()
	}
	return reservation, nil
}

func (f *fakeVerificationStore) DeleteChallenge(_ context.Context, _ string, challengeID string) error {
	f.deleteCalls++
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if f.challenge != nil && f.challenge.ID == challengeID {
		f.challenge = nil
		f.cooldownUntil = time.Time{}
	}
	return nil
}

func newTestVerificationHandlers(store VerificationStore, queue EmailQueue, now time.Time) *EmailVerificationHandlers {
	handlers := NewEmailVerificationHandlers(store, queue, []byte("test-jwt-secret"))
	handlers.now = func() time.Time { return now }
	handlers.generateCode = func() (string, error) { return "042137", nil }
	handlers.generateChallengeID = func() (string, error) { return "challenge-1", nil }
	return handlers
}

func TestSendCodeQueuesOTPAndVerifyMarksEmailVerified(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	createdAt := collection.docs[settingsDocumentID]["created_at"]
	store := newFakeVerificationStore(now)
	queue := &fakeEmailQueue{}
	handlers := newTestVerificationHandlers(store, queue, now)

	sendContext, sendRecorder := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)

	if sendRecorder.Code != http.StatusAccepted {
		t.Fatalf("expected status 202, got %d: %s", sendRecorder.Code, sendRecorder.Body.String())
	}
	sendBody := decodeBody(t, sendRecorder)
	if sendBody["resend_after_seconds"] != float64(60) || sendBody["expires_in_seconds"] != float64(600) || sendBody["verification_pending"] != true {
		t.Fatalf("unexpected send response: %#v", sendBody)
	}
	if strings.Contains(sendRecorder.Body.String(), "042137") {
		t.Fatal("response must not contain the verification code")
	}
	if len(queue.envelopes) != 1 {
		t.Fatalf("expected one queued email, got %d", len(queue.envelopes))
	}
	envelope := queue.envelopes[0]
	if envelope.Type != "otp" || envelope.To != "owner@example.com" || envelope.Subject == "" {
		t.Fatalf("unexpected envelope: %#v", envelope)
	}
	if !strings.Contains(envelope.Text, "042137") || !strings.Contains(envelope.HTML, "<strong>042137</strong>") {
		t.Fatalf("expected code in email bodies: %#v", envelope)
	}
	if !strings.Contains(envelope.Text, "10 minutes") || !strings.Contains(envelope.HTML, "10 minutes") {
		t.Fatal("expected expiry guidance in email bodies")
	}
	if store.challenge == nil || store.challenge.EmailDigest == "owner@example.com" || store.challenge.CodeMAC == "042137" {
		t.Fatalf("expected a bound, keyed challenge, got %#v", store.challenge)
	}

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	verifyBody := decodeBody(t, verifyRecorder)
	if verifyBody["email"] != "owner@example.com" || verifyBody["email_verified"] != true || verifyBody["email_verified_at"] == nil {
		t.Fatalf("unexpected verify response: %#v", verifyBody)
	}
	if store.challenge != nil {
		t.Fatal("expected challenge to be consumed after successful verification")
	}
	doc := collection.docs[settingsDocumentID]
	if doc["email_verified"] != true {
		t.Fatalf("expected stored email_verified true, got %#v", doc["email_verified"])
	}
	if _, ok := doc["email_verified_at"].(*timestamppb.Timestamp); !ok {
		t.Fatalf("expected email_verified_at timestamp, got %#v", doc["email_verified_at"])
	}
	if doc["created_at"] != createdAt {
		t.Fatal("expected created_at to be preserved")
	}
}

func TestVerifyCodeRejectsWrongCodeAndKeepsChallenge(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)

	wrongContext, wrongRecorder := newSettingsContext(t, http.MethodPost, `{"code":"999999"}`, "user-a")
	handlers.VerifyCode(wrongContext)
	if wrongRecorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", wrongRecorder.Code)
	}
	if body := decodeBody(t, wrongRecorder); body["error"] != invalidVerificationCodeMessage {
		t.Fatalf("unexpected error body: %#v", body)
	}
	if store.challenge == nil || store.attempts != 1 {
		t.Fatalf("expected challenge to remain with one attempt, challenge=%v attempts=%d", store.challenge, store.attempts)
	}
	if collection.docs[settingsDocumentID]["email_verified"] != false {
		t.Fatal("wrong code must not verify the email")
	}

	rightContext, rightRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(rightContext)
	if rightRecorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 after a later correct code, got %d: %s", rightRecorder.Code, rightRecorder.Body.String())
	}
}

func TestVerifyCodeLocksAfterMaximumWrongAttempts(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	// Build a valid challenge via SendCode, then leave only one attempt.
	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)
	store.attempts = maxVerificationAttempts - 1

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"999999"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	if store.challenge != nil {
		t.Fatal("expected exhausted challenge to be removed")
	}
	if collection.docs[settingsDocumentID]["email_verified"] != false {
		t.Fatal("exhausted attempts must not verify the email")
	}
}

func TestVerifyCodeRejectsExpiredOrMissingChallenge(t *testing.T) {
	client, now := setupSettingsTest(t)
	seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", verifyRecorder.Code)
	}
	if body := decodeBody(t, verifyRecorder); body["error"] != invalidVerificationCodeMessage {
		t.Fatalf("unexpected error body: %#v", body)
	}
}

func TestSendCodeEnforcesCooldownAndHourlyLimit(t *testing.T) {
	t.Run("cooldown with pending challenge", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
		store := newFakeVerificationStore(now)
		handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

		firstContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
		handlers.SendCode(firstContext)

		secondContext, secondRecorder := newSettingsContext(t, http.MethodPost, "", "user-a")
		handlers.SendCode(secondContext)

		if secondRecorder.Code != http.StatusTooManyRequests {
			t.Fatalf("expected status 429, got %d", secondRecorder.Code)
		}
		body := decodeBody(t, secondRecorder)
		if body["verification_pending"] != true || body["retry_after_seconds"] != float64(60) {
			t.Fatalf("unexpected cooldown response: %#v", body)
		}
		if store.beginCalls != 2 {
			t.Fatalf("expected two store checks, got %d", store.beginCalls)
		}
	})

	t.Run("hourly limit without active challenge", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
		store := newFakeVerificationStore(now)
		store.sends = maxVerificationSendsPerHour
		store.windowStart = now
		handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

		context, recorder := newSettingsContext(t, http.MethodPost, "", "user-a")
		handlers.SendCode(context)

		if recorder.Code != http.StatusTooManyRequests {
			t.Fatalf("expected status 429, got %d", recorder.Code)
		}
		body := decodeBody(t, recorder)
		if body["verification_pending"] != false || body["retry_after_seconds"] != float64(3600) {
			t.Fatalf("unexpected hourly limit response: %#v", body)
		}
	})
}

func TestSendCodeRollsBackWhenQueueFails(t *testing.T) {
	client, now := setupSettingsTest(t)
	seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	queue := &fakeEmailQueue{err: errors.New("redis down")}
	handlers := newTestVerificationHandlers(store, queue, now)

	context, recorder := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(context)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d", recorder.Code)
	}
	if store.rollbackCalls != 1 {
		t.Fatalf("expected one rollback, got %d", store.rollbackCalls)
	}
	if store.challenge != nil || store.sends != 0 {
		t.Fatalf("expected staged challenge and send count to be rolled back, challenge=%v sends=%d", store.challenge, store.sends)
	}
}

func TestResendReplacesChallengeAndInvalidatesOldCode(t *testing.T) {
	client, now := setupSettingsTest(t)
	seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	queue := &fakeEmailQueue{}
	handlers := newTestVerificationHandlers(store, queue, now)

	nextCode := "042137"
	nextChallenge := "challenge-1"
	handlers.generateCode = func() (string, error) { return nextCode, nil }
	handlers.generateChallengeID = func() (string, error) { return nextChallenge, nil }

	firstContext, firstRecorder := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(firstContext)
	if firstRecorder.Code != http.StatusAccepted {
		t.Fatalf("expected first send 202, got %d", firstRecorder.Code)
	}

	// Simulate the user and target cooldowns elapsing while the first code is still unexpired.
	store.cooldownUntil = now.Add(-time.Second)
	if store.challenge != nil {
		store.targetCooldown[store.challenge.TargetDigest] = now.Add(-time.Second)
	}
	nextCode = "654321"
	nextChallenge = "challenge-2"
	secondContext, secondRecorder := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(secondContext)
	if secondRecorder.Code != http.StatusAccepted {
		t.Fatalf("expected resend 202, got %d: %s", secondRecorder.Code, secondRecorder.Body.String())
	}
	if len(queue.envelopes) != 2 || !strings.Contains(queue.envelopes[1].Text, "654321") {
		t.Fatalf("expected second email with new code, got %#v", queue.envelopes)
	}

	oldContext, oldRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(oldContext)
	if oldRecorder.Code != http.StatusBadRequest {
		t.Fatalf("expected old code to be invalid, got %d", oldRecorder.Code)
	}

	newContext, newRecorder := newSettingsContext(t, http.MethodPost, `{"code":"654321"}`, "user-a")
	handlers.VerifyCode(newContext)
	if newRecorder.Code != http.StatusOK {
		t.Fatalf("expected new code to verify, got %d: %s", newRecorder.Code, newRecorder.Body.String())
	}
}

func TestVerifyCodeRejectsCodeIssuedForPreviousEmail(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)

	// Simulate the saved address changing before verification.
	collection.docs[settingsDocumentID]["email"] = "new@example.com"
	collection.docs[settingsDocumentID]["email_verified"] = false
	delete(collection.docs[settingsDocumentID], "email_verified_at")

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusConflict {
		t.Fatalf("expected status 409, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	if collection.docs[settingsDocumentID]["email"] != "new@example.com" || collection.docs[settingsDocumentID]["email_verified"] != false {
		t.Fatal("code for the previous address must not verify the new address")
	}
	if store.challenge != nil {
		t.Fatal("expected stale challenge to be removed")
	}
}

func TestVerifyCodeConditionalUpdatePreventsConcurrentEmailChange(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)

	collection.beforeUpdate = func(_ interface{}, _ interface{}) {
		collection.docs[settingsDocumentID]["email"] = "changed@example.com"
		collection.docs[settingsDocumentID]["email_verified"] = false
		delete(collection.docs[settingsDocumentID], "email_verified_at")
	}

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusConflict {
		t.Fatalf("expected status 409, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	doc := collection.docs[settingsDocumentID]
	if doc["email"] != "changed@example.com" || doc["email_verified"] != false {
		t.Fatalf("concurrent email change must not be verified, got %#v", doc)
	}
}

func TestVerificationRequiresUnverifiedSavedEmail(t *testing.T) {
	tests := []struct {
		name        string
		seed        bool
		email       string
		verified    bool
		method      string
		body        string
		wantStatus  int
		wantMessage string
	}{
		{name: "send without settings", method: http.MethodPost, wantStatus: http.StatusConflict, wantMessage: "Save an email address before requesting verification"},
		{name: "send with empty email", seed: true, method: http.MethodPost, wantStatus: http.StatusConflict, wantMessage: "Save an email address before requesting verification"},
		{name: "send for verified email", seed: true, email: "owner@example.com", verified: true, method: http.MethodPost, wantStatus: http.StatusConflict, wantMessage: "Email is already verified"},
		{name: "verify without settings", method: http.MethodPost, body: `{"code":"042137"}`, wantStatus: http.StatusConflict, wantMessage: "No email address saved"},
		{name: "verify with empty email", seed: true, body: `{"code":"042137"}`, method: http.MethodPost, wantStatus: http.StatusConflict, wantMessage: "No email address saved"},
		{name: "verify already verified", seed: true, email: "owner@example.com", verified: true, body: `{"code":"042137"}`, method: http.MethodPost, wantStatus: http.StatusConflict, wantMessage: "Email is already verified"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, now := setupSettingsTest(t)
			if test.seed {
				seedSettings(client.collection("cover_letter_user-a"), now, test.email, test.verified)
			}
			store := newFakeVerificationStore(now)
			handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
			context, recorder := newSettingsContext(t, test.method, test.body, "user-a")

			if strings.HasPrefix(test.name, "verify") {
				handlers.VerifyCode(context)
			} else {
				handlers.SendCode(context)
			}

			if recorder.Code != test.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", test.wantStatus, recorder.Code, recorder.Body.String())
			}
			if body := decodeBody(t, recorder); body["error"] != test.wantMessage {
				t.Fatalf("unexpected error: %#v", body)
			}
			if store.beginCalls != 0 || store.reserveCalls != 0 {
				t.Fatal("expected no verification store access")
			}
		})
	}
}

func TestVerificationRejectsMalformedCodesWithoutReservingAttempt(t *testing.T) {
	client, now := setupSettingsTest(t)
	seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	for _, body := range []string{`{}`, `{"code":""}`, `{"code":"12345"}`, `{"code":"1234567"}`, `{"code":"12345a"}`, `{"code":123456}`, `{"code":`} {
		context, recorder := newSettingsContext(t, http.MethodPost, body, "user-a")
		handlers.VerifyCode(context)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("body %q: expected status 400, got %d", body, recorder.Code)
		}
	}
	if store.reserveCalls != 0 {
		t.Fatalf("malformed codes must not consume attempts, got %d calls", store.reserveCalls)
	}
}

func TestVerificationReturnsServiceUnavailableOnDependencyErrors(t *testing.T) {
	t.Run("send store error", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
		store := newFakeVerificationStore(now)
		store.beginErr = errors.New("redis down")
		handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
		context, recorder := newSettingsContext(t, http.MethodPost, "", "user-a")

		handlers.SendCode(context)

		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected status 503, got %d", recorder.Code)
		}
	})

	t.Run("verify store error", func(t *testing.T) {
		client, now := setupSettingsTest(t)
		seedSettings(client.collection("cover_letter_user-a"), now, "owner@example.com", false)
		store := newFakeVerificationStore(now)
		store.reserveErr = errors.New("redis down")
		handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)
		context, recorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")

		handlers.VerifyCode(context)

		if recorder.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected status 503, got %d", recorder.Code)
		}
	})
}

func TestVerificationMACDependsOnSecretAndUser(t *testing.T) {
	now := time.Now().UTC()
	first := newTestVerificationHandlers(newFakeVerificationStore(now), &fakeEmailQueue{}, now)
	second := NewEmailVerificationHandlers(newFakeVerificationStore(now), &fakeEmailQueue{}, []byte("other-secret"))
	second.now = func() time.Time { return now }

	firstDigest := first.emailDigest("user-a", "owner@example.com")
	if firstDigest == first.emailDigest("user-b", "owner@example.com") {
		t.Fatal("email digest must be scoped by user")
	}
	if firstDigest == second.emailDigest("user-a", "owner@example.com") {
		t.Fatal("email digest must depend on the server secret")
	}
	if first.codeMAC("user-a", "challenge", firstDigest, "042137") == first.codeMAC("user-a", "challenge", firstDigest, "042138") {
		t.Fatal("code MAC must depend on the code")
	}
}

func TestVerificationCodeFormatting(t *testing.T) {
	for index := 0; index < 50; index++ {
		code, err := randomVerificationCode()
		if err != nil {
			t.Fatalf("randomVerificationCode returned error: %v", err)
		}
		if !isSixDigitCode(code) {
			t.Fatalf("generated code is not six digits: %q", code)
		}
	}

	challengeID, err := randomChallengeID()
	if err != nil || len(challengeID) != 32 {
		t.Fatalf("unexpected challenge ID %q (err=%v)", challengeID, err)
	}

	valid := []string{"000000", "042137", "999999"}
	for _, code := range valid {
		if !isSixDigitCode(code) {
			t.Fatalf("expected %q to be valid", code)
		}
	}
	invalid := []string{"", "12345", "1234567", "12345a", " 12345"}
	for _, code := range invalid {
		if isSixDigitCode(code) {
			t.Fatalf("expected %q to be invalid", code)
		}
	}
}

func TestEmailVerificationHandlersRequireAuthentication(t *testing.T) {
	now := time.Now().UTC()
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, sendRecorder := newSettingsContext(t, http.MethodPost, "", "")
	handlers.SendCode(sendContext)
	if sendRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected send status 401, got %d", sendRecorder.Code)
	}

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "")
	handlers.VerifyCode(verifyContext)
	if verifyRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected verify status 401, got %d", verifyRecorder.Code)
	}
	if store.beginCalls != 0 || store.reserveCalls != 0 {
		t.Fatal("unauthenticated requests must not reach the verification store")
	}
}

func TestVerificationSuccessDoesNotFailWhenConsumeCleanupFails(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)
	store.deleteErr = errors.New("redis unavailable")

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137"}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusOK {
		t.Fatalf("expected verification success despite cleanup failure, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	doc := collection.docs[settingsDocumentID]
	if doc["email_verified"] != true {
		t.Fatalf("expected verified document, got %#v", doc)
	}
}

func TestVerificationHandlersIgnoreClientSuppliedVerificationFields(t *testing.T) {
	client, now := setupSettingsTest(t)
	collection := client.collection("cover_letter_user-a")
	seedSettings(collection, now, "owner@example.com", false)
	store := newFakeVerificationStore(now)
	handlers := newTestVerificationHandlers(store, &fakeEmailQueue{}, now)

	sendContext, _ := newSettingsContext(t, http.MethodPost, "", "user-a")
	handlers.SendCode(sendContext)

	verifyContext, verifyRecorder := newSettingsContext(t, http.MethodPost, `{"code":"042137","email":"attacker@example.com","email_verified":true}`, "user-a")
	handlers.VerifyCode(verifyContext)

	if verifyRecorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", verifyRecorder.Code, verifyRecorder.Body.String())
	}
	if collection.docs[settingsDocumentID]["email"] != "owner@example.com" {
		t.Fatalf("client-supplied email must be ignored, got %#v", collection.docs[settingsDocumentID]["email"])
	}
}
