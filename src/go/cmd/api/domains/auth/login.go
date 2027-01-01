package auth

import (
	"crypto/subtle"
	"net/http"
	"strconv"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/internal/authutil"
	"github.com/gin-gonic/gin"
)

const (
	dummyPassword        = "coverletter-disabled-password-comparison"
	tooManyLoginAttempts = "Too many attempts. Try again later."
)

var (
	loginAccountPolicy = PasswordPolicy{
		Threshold:      loginAccountFailureThreshold,
		BaseDelay:      passwordLockoutBaseDelay,
		MaxDelay:       passwordLockoutMaxDelay,
		Retention:      passwordAttemptRetention,
		ResetOnSuccess: true,
	}
	loginIPPolicy = PasswordPolicy{
		Threshold: loginIPFailureThreshold,
		BaseDelay: passwordLockoutBaseDelay,
		MaxDelay:  passwordLockoutMaxDelay,
		Retention: passwordAttemptRetention,
	}
)

// Login handles the optional email/password fallback and returns a user JWT.
// The optional guard is variadic for compatibility with callers that only need
// the credential check; production wiring always supplies a Redis guard.
func Login(jwtSecret []byte, guards ...PasswordAttemptGuard) gin.HandlerFunc {
	var guard PasswordAttemptGuard
	if len(guards) > 0 {
		guard = guards[0]
	}
	return loginHandler(jwtSecret, guard, middleware.ClientIP)
}

func loginHandler(jwtSecret []byte, guard PasswordAttemptGuard, clientIP func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		credentials, err := loadPasswordCredentials()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Configuration error"})
			return
		}
		if len(credentials) == 0 {
			c.JSON(http.StatusForbidden, gin.H{"error": "Password login is disabled"})
			return
		}

		var request models.PasswordLoginRequest
		if err := c.ShouldBindJSON(&request); err != nil {
			if middleware.RespondBindError(c, err) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
			return
		}

		email, valid := authutil.NormalizeEmail(request.GetEmail())
		if !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid email address"})
			return
		}

		reservation, allowed := reservePasswordLogin(c, guard, email, clientIP(c))
		if !allowed.Allowed {
			writePasswordLockout(c, allowed.RetryAfter)
			return
		}

		expected, exists := credentials[email]
		if !exists {
			expected = dummyPassword
		}
		passwordMatches := subtle.ConstantTimeCompare([]byte(expected), []byte(request.GetPassword())) == 1
		if !exists || !passwordMatches {
			finishPasswordLogin(c, guard, reservation, attemptResultFailure)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}

		finishPasswordLogin(c, guard, reservation, attemptResultSuccess)
		token, err := signUserToken(jwtSecret, email, time.Now())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Token error"})
			return
		}
		c.JSON(http.StatusOK, models.AuthTokenResponse{Token: token})
	}
}

func reservePasswordLogin(c *gin.Context, guard PasswordAttemptGuard, email string, ip string) (PasswordReservation, AttemptDecision) {
	if guard == nil {
		return PasswordReservation{}, AttemptDecision{Allowed: true}
	}
	reservation, decision, err := guard.Reserve(c.Request.Context(), []PasswordCheck{
		{Scope: "user-login-account", Identifier: email, Policy: loginAccountPolicy},
		{Scope: "user-login-ip", Identifier: ip, Policy: loginIPPolicy},
	})
	if err != nil {
		logAuthGuardError("login attempt reservation", err)
		return PasswordReservation{}, AttemptDecision{Allowed: true}
	}
	return reservation, decision
}

func finishPasswordLogin(c *gin.Context, guard PasswordAttemptGuard, reservation PasswordReservation, result string) {
	if guard == nil || len(reservation.checks) == 0 {
		return
	}
	if err := guard.Finish(c.Request.Context(), reservation, result); err != nil {
		logAuthGuardError("login attempt completion", err)
	}
}

func writePasswordLockout(c *gin.Context, retryAfter time.Duration) {
	seconds := durationSecondsOTP(retryAfter)
	c.Header("Retry-After", strconv.Itoa(seconds))
	c.JSON(http.StatusTooManyRequests, gin.H{
		"error":               tooManyLoginAttempts,
		"retry_after_seconds": seconds,
	})
}
