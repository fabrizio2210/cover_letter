package auth

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// AuthConfig reports public, non-sensitive login capabilities.
func AuthConfig(c *gin.Context) {
	credentials, err := loadPasswordCredentials()
	enabled := err == nil && len(credentials) > 0
	c.JSON(http.StatusOK, gin.H{"password_login_enabled": enabled})
}
