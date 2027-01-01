package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"os"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

var (
	adminIPPolicy = PasswordPolicy{
		Threshold: adminIPFailureThreshold,
		BaseDelay: passwordLockoutBaseDelay,
		MaxDelay:  passwordLockoutMaxDelay,
		Retention: passwordAttemptRetention,
	}
	adminGlobalPolicy = PasswordPolicy{
		Threshold: adminGlobalFailureThreshold,
		BaseDelay: passwordLockoutBaseDelay,
		MaxDelay:  passwordLockoutMaxDelay,
		Retention: passwordAttemptRetention,
	}
)

// AdminLogin handles admin login and returns a JWT with role: "admin".
// It uses a separate ADMIN_JWT_SECRET so admin tokens cannot be forged
// with the regular JWT_SECRET, and vice versa.
func AdminLogin(adminJWTSecret []byte, guards ...PasswordAttemptGuard) gin.HandlerFunc {
	var guard PasswordAttemptGuard
	if len(guards) > 0 {
		guard = guards[0]
	}
	return adminLoginHandler(adminJWTSecret, guard, middleware.ClientIP)
}

func adminLoginHandler(adminJWTSecret []byte, guard PasswordAttemptGuard, clientIP func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if len(adminJWTSecret) == 0 {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Configuration error"})
			return
		}

		var req struct {
			Password string `json:"password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			if middleware.RespondBindError(c, err) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
			return
		}

		reservation, allowed := reserveAdminLogin(c, guard, clientIP(c))
		if !allowed.Allowed {
			writePasswordLockout(c, allowed.RetryAfter)
			return
		}

		adminPass := os.Getenv("ADMIN_PASSWORD")
		expected := adminPass
		if expected == "" {
			expected = dummyPassword
		}
		passwordMatches := constantTimePasswordEqual(req.Password, expected)
		if adminPass == "" || !passwordMatches {
			finishPasswordLogin(c, guard, reservation, attemptResultFailure)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}

		finishPasswordLogin(c, guard, reservation, attemptResultSuccess)
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":  "admin",
			"role": "admin",
			"exp":  time.Now().Add(24 * time.Hour).Unix(),
		})
		tokenString, err := token.SignedString(adminJWTSecret)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Token error"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"token": tokenString})
	}
}

func reserveAdminLogin(c *gin.Context, guard PasswordAttemptGuard, ip string) (PasswordReservation, AttemptDecision) {
	if guard == nil {
		return PasswordReservation{}, AttemptDecision{Allowed: true}
	}
	reservation, decision, err := guard.Reserve(c.Request.Context(), []PasswordCheck{
		{Scope: "admin-login-ip", Identifier: ip, Policy: adminIPPolicy},
		{Scope: "admin-login-global", Identifier: "global", Policy: adminGlobalPolicy},
	})
	if err != nil {
		logAuthGuardError("admin login attempt reservation", err)
		return PasswordReservation{}, AttemptDecision{Allowed: true}
	}
	return reservation, decision
}

func constantTimePasswordEqual(candidate, expected string) bool {
	candidateDigest := sha256.Sum256([]byte(candidate))
	expectedDigest := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(candidateDigest[:], expectedDigest[:]) == 1
}
