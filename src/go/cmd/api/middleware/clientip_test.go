package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func clientIPTestRouter(t *testing.T, trusted string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := ConfigureTrustedProxies(router, trusted); err != nil {
		t.Fatalf("configure trusted proxies: %v", err)
	}
	router.GET("/ip", func(c *gin.Context) {
		c.String(http.StatusOK, ClientIP(c))
	})
	return router
}

func TestClientIPIgnoresForwardedHeaderWithoutTrustedProxy(t *testing.T) {
	router := clientIPTestRouter(t, "")
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "198.51.100.20:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	if recorder.Body.String() != "198.51.100.20" {
		t.Fatalf("unexpected client IP: %q", recorder.Body.String())
	}
}

func TestClientIPUsesForwardedHeaderFromTrustedProxy(t *testing.T) {
	router := clientIPTestRouter(t, "192.0.2.0/24")
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.99")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	if recorder.Body.String() != "203.0.113.99" {
		t.Fatalf("unexpected client IP: %q", recorder.Body.String())
	}
}

func TestConfigureTrustedProxiesRejectsInvalidEntries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	for _, value := range []string{"not-an-ip", "10.0.0.0/99", "192.0.2.1, nope"} {
		if err := ConfigureTrustedProxies(router, value); err == nil {
			t.Fatalf("expected invalid proxy configuration for %q", value)
		}
	}
}
