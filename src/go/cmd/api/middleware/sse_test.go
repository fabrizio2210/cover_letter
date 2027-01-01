package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPrepareSSEAllowsStreamingBeyondWriteTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/stream", func(c *gin.Context) {
		PrepareSSE(c)
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		c.Writer.Flush()
		time.Sleep(75 * time.Millisecond)
		_, _ = c.Writer.WriteString("data: ok\n\n")
		c.Writer.Flush()
	})
	server := httptest.NewUnstartedServer(router)
	server.Config.WriteTimeout = 20 * time.Millisecond
	server.Start()
	defer server.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(server.URL + "/stream")
	if err != nil {
		t.Fatalf("stream request: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if string(body) != "data: ok\n\n" {
		t.Fatalf("stream interrupted by write timeout: %q", string(body))
	}
}
