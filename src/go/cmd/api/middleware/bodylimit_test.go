package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func bodyLimitTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(BodyLimit())
	handler := func(c *gin.Context) {
		data, err := io.ReadAll(c.Request.Body)
		if err != nil {
			if RespondBindError(c, err) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"bytes": len(data)})
	}
	router.POST("/api/auth/otp/request", handler)
	router.POST("/api/job-descriptions", handler)
	return router
}

func TestBodyLimitRejectsOversizedContentLength(t *testing.T) {
	router := bodyLimitTestRouter()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/otp/request", strings.NewReader(strings.Repeat("a", int(AuthMaxBodyBytes)+1)))
	req.ContentLength = AuthMaxBodyBytes + 1
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBodyLimitRejectsOversizedChunkedBody(t *testing.T) {
	router := bodyLimitTestRouter()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/otp/request", io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("a"), int(AuthMaxBodyBytes)+1))))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBodyLimitAllowsWithinBoundsAndAppliesLargerDefault(t *testing.T) {
	router := bodyLimitTestRouter()
	small := httptest.NewRequest(http.MethodPost, "/api/auth/otp/request", strings.NewReader("hello"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, small)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected small auth body 200, got %d", rec.Code)
	}

	// A body above the auth cap but below the general API cap is accepted on
	// a non-auth route when streamed without Content-Length.
	body := bytes.Repeat([]byte("a"), int(AuthMaxBodyBytes)+100)
	req := httptest.NewRequest(http.MethodPost, "/api/job-descriptions", io.NopCloser(bytes.NewReader(body)))
	req.ContentLength = -1
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected general body 200, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRespondBindErrorOnlyHandlesMaxBytesErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	if RespondBindError(c, errors.New("other")) {
		t.Fatal("expected non-max-bytes error not handled")
	}
	maxErr := &http.MaxBytesError{Limit: 16}
	if !IsBodyTooLarge(maxErr) {
		t.Fatal("expected MaxBytesError detection")
	}
	if !RespondBindError(c, maxErr) || rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 response, got code=%d", rec.Code)
	}
}
