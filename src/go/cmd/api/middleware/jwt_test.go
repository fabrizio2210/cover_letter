package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func middlewareTestRouter(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/protected", handler, func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"userId": c.GetString("userId"), "role": c.GetString("role")})
	})
	return router
}

func requestWithToken(router http.Handler, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	return recorder
}

func signMiddlewareToken(t *testing.T, method jwt.SigningMethod, secret []byte, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	signed, err := token.SignedString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestJWTMiddlewareAcceptsValidHS256Token(t *testing.T) {
	secret := []byte("user-secret")
	token := signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{
		"sub": "user-123",
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	recorder := requestWithToken(middlewareTestRouter(JWT(secret)), token)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestJWTMiddlewareRejectsInvalidTokens(t *testing.T) {
	secret := []byte("user-secret")
	validClaims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "user-123", "exp": time.Now().Add(time.Hour).Unix()}
	}
	tests := []struct {
		name  string
		token string
	}{
		{name: "missing token"},
		{name: "missing expiration", token: signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{"sub": "user-123"})},
		{name: "expired", token: signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{"sub": "user-123", "exp": time.Now().Add(-time.Hour).Unix()})},
		{name: "missing sub", token: signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()})},
		{name: "empty sub", token: signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{"sub": "  ", "exp": time.Now().Add(time.Hour).Unix()})},
		{name: "non-string sub", token: signMiddlewareToken(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{"sub": 123, "exp": time.Now().Add(time.Hour).Unix()})},
		{name: "wrong method", token: signMiddlewareToken(t, jwt.SigningMethodHS384, secret, validClaims())},
		{name: "wrong secret", token: signMiddlewareToken(t, jwt.SigningMethodHS256, []byte("other-secret"), validClaims())},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recorder := requestWithToken(middlewareTestRouter(JWT(secret)), tc.token)
			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d: %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestJWTMiddlewareRejectsEmptySecret(t *testing.T) {
	recorder := requestWithToken(middlewareTestRouter(JWT(nil)), "anything")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", recorder.Code)
	}
}

func TestAdminMiddlewareRequiresAdminClaims(t *testing.T) {
	secret := []byte("admin-secret")
	validClaims := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": "admin", "role": "admin", "exp": time.Now().Add(time.Hour).Unix()}
	}
	validToken := signMiddlewareToken(t, jwt.SigningMethodHS256, secret, validClaims())
	recorder := requestWithToken(middlewareTestRouter(Admin(secret)), validToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}

	nonAdmin := validClaims()
	nonAdmin["role"] = "user"
	recorder = requestWithToken(middlewareTestRouter(Admin(secret)), signMiddlewareToken(t, jwt.SigningMethodHS256, secret, nonAdmin))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin role, got %d", recorder.Code)
	}

	noSub := validClaims()
	delete(noSub, "sub")
	recorder = requestWithToken(middlewareTestRouter(Admin(secret)), signMiddlewareToken(t, jwt.SigningMethodHS256, secret, noSub))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing admin sub, got %d", recorder.Code)
	}

	noExp := validClaims()
	delete(noExp, "exp")
	recorder = requestWithToken(middlewareTestRouter(Admin(secret)), signMiddlewareToken(t, jwt.SigningMethodHS256, secret, noExp))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing admin exp, got %d", recorder.Code)
	}

	wrongMethod := signMiddlewareToken(t, jwt.SigningMethodHS384, secret, validClaims())
	recorder = requestWithToken(middlewareTestRouter(Admin(secret)), wrongMethod)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong admin algorithm, got %d", recorder.Code)
	}

	recorder = requestWithToken(middlewareTestRouter(Admin(nil)), validToken)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for empty admin secret, got %d", recorder.Code)
	}
}
