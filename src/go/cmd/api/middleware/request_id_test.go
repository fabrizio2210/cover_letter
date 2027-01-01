package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func requestIDTestRouter(captured *string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestID())
	router.GET("/", func(c *gin.Context) {
		*captured = c.GetString("requestId")
		c.Status(http.StatusOK)
	})
	return router
}

func TestRequestIDPreservesSafeValue(t *testing.T) {
	var captured string
	router := requestIDTestRouter(&captured)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-ID", "req_ABC-123:456.def")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-ID") != "req_ABC-123:456.def" || captured != "req_ABC-123:456.def" {
		t.Fatalf("safe request id not preserved: header=%q context=%q", rec.Header().Get("X-Request-ID"), captured)
	}
}

func TestRequestIDReplacesUnsafeOrOversizedValues(t *testing.T) {
	values := []string{
		strings.Repeat("a", maxRequestIDLength+1),
		"bad value",
		"bad\r\nInjected: yes",
		"bad\x00value",
		"caf\u00e9",
		"bad/header",
	}
	for _, value := range values {
		var captured string
		router := requestIDTestRouter(&captured)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Request-ID", value)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		got := rec.Header().Get("X-Request-ID")
		if got == value || !isSafeRequestID(got) || len(got) > maxRequestIDLength {
			t.Fatalf("unsafe request id %q produced unsafe response %q", value, got)
		}
		if captured != got {
			t.Fatalf("context/header mismatch: %q vs %q", captured, got)
		}
	}
}

func TestRequestIDGeneratesSafeValueWhenAbsent(t *testing.T) {
	var captured string
	router := requestIDTestRouter(&captured)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	got := rec.Header().Get("X-Request-ID")
	if got == "" || !isSafeRequestID(got) || captured != got {
		t.Fatalf("unexpected generated request id header=%q context=%q", got, captured)
	}
}
