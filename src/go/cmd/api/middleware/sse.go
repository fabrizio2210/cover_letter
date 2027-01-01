package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// PrepareSSE clears server read/write deadlines for a long-lived SSE response.
func PrepareSSE(c *gin.Context) {
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Time{})
	_ = controller.SetReadDeadline(time.Time{})
}
