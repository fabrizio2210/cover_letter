package middleware

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	DefaultMaxBodyBytes int64 = 256 * 1024
	AuthMaxBodyBytes    int64 = 16 * 1024
)

func isAuthBodyLimitRoute(path string) bool {
	switch path {
	case "/api/login", "/api/admin/login", "/api/settings/email/verify":
		return true
	default:
		return strings.HasPrefix(path, "/api/auth/")
	}
}

func bodyLimitForPath(path string) int64 {
	if isAuthBodyLimitRoute(path) {
		return AuthMaxBodyBytes
	}
	return DefaultMaxBodyBytes
}

// IsBodyTooLarge reports whether an error came from http.MaxBytesReader.
func IsBodyTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

// RespondBindError writes a 413 for oversized bodies and returns true when it
// handled the error.
func RespondBindError(c *gin.Context, err error) bool {
	if !IsBodyTooLarge(err) {
		return false
	}
	c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Request body too large"})
	return true
}

// BodyLimit bounds request bodies before handlers read them.
func BodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil {
			c.Next()
			return
		}
		limit := bodyLimitForPath(c.Request.URL.Path)
		if c.Request.ContentLength > limit {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Request body too large"})
			return
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}
