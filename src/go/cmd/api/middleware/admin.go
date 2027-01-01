package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Admin is a middleware that requires a valid JWT signed with the admin secret
// and a role claim equal to "admin". It must be applied after a route group
// that is separate from the regular user JWT middleware.
func Admin(adminJWTSecret []byte) gin.HandlerFunc {
	return func(c *gin.Context) {
		if len(adminJWTSecret) == 0 {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Configuration error"})
			return
		}
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Authorization header is missing"})
			return
		}

		parts := strings.Split(authHeader, " ")
		if len(parts) != 2 || parts[0] != "Bearer" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Authorization header format must be Bearer {token}"})
			return
		}

		claims, valid := parseHS256Token(parts[1], adminJWTSecret)
		if !valid {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired token"})
			return
		}
		sub, _ := claims["sub"].(string)
		if strings.TrimSpace(sub) == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired token"})
			return
		}
		role, _ := claims["role"].(string)
		if role != "admin" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Forbidden"})
			return
		}

		c.Set("userId", sub)
		c.Set("role", role)
		c.Next()
	}
}
