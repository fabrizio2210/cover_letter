package auth

import (
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/fabrizio2210/cover_letter/src/go/cmd/api/models"
	"github.com/fabrizio2210/cover_letter/src/go/internal/authutil"
	"github.com/gin-gonic/gin"
)

const dummyPassword = "coverletter-disabled-password-comparison"

// Login handles the optional email/password fallback and returns a user JWT.
func Login(jwtSecret []byte) gin.HandlerFunc {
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
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
			return
		}

		email, valid := authutil.NormalizeEmail(request.GetEmail())
		if !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid email address"})
			return
		}

		expected, exists := credentials[email]
		if !exists {
			expected = dummyPassword
		}
		passwordMatches := subtle.ConstantTimeCompare([]byte(expected), []byte(request.GetPassword())) == 1

		if !exists || !passwordMatches {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
			return
		}

		token, err := signUserToken(jwtSecret, email, time.Now())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Token error"})
			return
		}
		c.JSON(http.StatusOK, models.AuthTokenResponse{Token: token})
	}
}
