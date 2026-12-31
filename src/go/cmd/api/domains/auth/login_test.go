package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	apitesting "github.com/fabrizio2210/cover_letter/src/go/cmd/api/testing"
	"github.com/golang-jwt/jwt/v5"
)

func TestLogin(t *testing.T) {
	authUsersJSON := `{"owner@example.com":"correct-password"," Another@Example.com ":"another-password"}`
	tests := []struct {
		name          string
		requestBody   string
		authUsersJSON *string
		expectStatus  int
		expectError   string
		expectSub     string
	}{
		{
			name:         "disabled when env is unset",
			requestBody:  `{"email":"owner@example.com","password":"correct-password"}`,
			expectStatus: http.StatusForbidden,
			expectError:  "Password login is disabled",
		},
		{
			name:          "disabled for empty object",
			requestBody:   `{"email":"owner@example.com","password":"correct-password"}`,
			authUsersJSON: ptrString(`{}`),
			expectStatus:  http.StatusForbidden,
			expectError:   "Password login is disabled",
		},
		{
			name:          "malformed configuration",
			requestBody:   `{"email":"owner@example.com","password":"correct-password"}`,
			authUsersJSON: ptrString(`{`),
			expectStatus:  http.StatusInternalServerError,
			expectError:   "Configuration error",
		},
		{
			name:          "invalid json request",
			requestBody:   `{"email":`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusBadRequest,
			expectError:   "Invalid request",
		},
		{
			name:          "invalid email",
			requestBody:   `{"email":"not-an-email","password":"correct-password"}`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusBadRequest,
			expectError:   "Invalid email address",
		},
		{
			name:          "unknown email is unauthorized",
			requestBody:   `{"email":"missing@example.com","password":"correct-password"}`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusUnauthorized,
			expectError:   "Unauthorized",
		},
		{
			name:          "wrong password is unauthorized",
			requestBody:   `{"email":"owner@example.com","password":"wrong-password"}`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusUnauthorized,
			expectError:   "Unauthorized",
		},
		{
			name:          "normalized email signs canonical sub",
			requestBody:   `{"email":" OWNER@Example.COM ","password":"correct-password"}`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusOK,
			expectSub:     expectedSubForEmail("owner@example.com"),
		},
		{
			name:          "configuration keys are normalized",
			requestBody:   `{"email":"another@example.com","password":"another-password"}`,
			authUsersJSON: &authUsersJSON,
			expectStatus:  http.StatusOK,
			expectSub:     expectedSubForEmail("another@example.com"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setAuthUsersJSONForTest(t, tc.authUsersJSON)
			t.Setenv("AUTH_USERS_JSON", valueOrEmpty(tc.authUsersJSON))
			if tc.authUsersJSON == nil {
				_ = os.Unsetenv("AUTH_USERS_JSON")
			}

			req, err := http.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(tc.requestBody))
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			ctx, recorder := apitesting.CreateGinTestContext(http.MethodPost, "/api/login", req)
			Login([]byte("jwt-secret"), nil)(ctx)

			if recorder.Code != tc.expectStatus {
				t.Fatalf("unexpected status: got %d, want %d: %s", recorder.Code, tc.expectStatus, recorder.Body.String())
			}
			var payload map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
				t.Fatalf("failed to unmarshal response: %v", err)
			}
			if tc.expectError != "" {
				if payload["error"] != tc.expectError {
					t.Fatalf("unexpected error: got %#v, want %q", payload["error"], tc.expectError)
				}
				return
			}
			token, _ := payload["token"].(string)
			validateJWTToken(t, token, []byte("jwt-secret"), tc.expectSub)
		})
	}
}

func TestAuthConfig(t *testing.T) {
	tests := []struct {
		name          string
		value         *string
		expectEnabled bool
	}{
		{name: "unset", value: nil, expectEnabled: false},
		{name: "empty object", value: ptrString(`{}`), expectEnabled: false},
		{name: "invalid json", value: ptrString(`{`), expectEnabled: false},
		{name: "non-object", value: ptrString(`[]`), expectEnabled: false},
		{name: "valid credentials", value: ptrString(`{"Owner@Example.com":"pw"}`), expectEnabled: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setAuthUsersJSONForTest(t, tc.value)
			if tc.value == nil {
				_ = os.Unsetenv("AUTH_USERS_JSON")
			} else {
				t.Setenv("AUTH_USERS_JSON", *tc.value)
			}
			ctx, recorder := apitesting.CreateGinTestContext(http.MethodGet, "/api/auth/config", nil)
			AuthConfig(ctx)
			if recorder.Code != http.StatusOK {
				t.Fatalf("unexpected status %d", recorder.Code)
			}
			var payload map[string]any
			_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
			if payload["password_login_enabled"] != tc.expectEnabled {
				t.Fatalf("unexpected payload %#v", payload)
			}
			if len(payload) != 1 {
				t.Fatalf("config leaked extra fields: %#v", payload)
			}
		})
	}
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func ptrString(v string) *string {
	return &v
}

func setAuthUsersJSONForTest(t *testing.T, authUsersJSON *string) {
	t.Helper()
	originalValue, wasSet := os.LookupEnv("AUTH_USERS_JSON")
	t.Cleanup(func() {
		if wasSet {
			_ = os.Setenv("AUTH_USERS_JSON", originalValue)
			return
		}
		_ = os.Unsetenv("AUTH_USERS_JSON")
	})
	if authUsersJSON == nil {
		_ = os.Unsetenv("AUTH_USERS_JSON")
		return
	}
	_ = os.Setenv("AUTH_USERS_JSON", *authUsersJSON)
}

func expectedSubForEmail(email string) string {
	h := sha256.Sum256([]byte(email))
	return hex.EncodeToString(h[:16])
}

func setAdminPasswordForTest(t *testing.T, adminPassword *string) {
	t.Helper()
	originalValue, wasSet := os.LookupEnv("ADMIN_PASSWORD")
	t.Cleanup(func() {
		if wasSet {
			_ = os.Setenv("ADMIN_PASSWORD", originalValue)
			return
		}
		_ = os.Unsetenv("ADMIN_PASSWORD")
	})
	if adminPassword == nil {
		_ = os.Unsetenv("ADMIN_PASSWORD")
		return
	}
	_ = os.Setenv("ADMIN_PASSWORD", *adminPassword)
}

func validateJWTToken(t *testing.T, tokenString string, jwtSecret []byte, expectedSub string) {
	t.Helper()
	parsedToken, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		if token.Method.Alg() != jwt.SigningMethodHS256.Alg() {
			return nil, fmt.Errorf("unexpected signing method: %s", token.Method.Alg())
		}
		return jwtSecret, nil
	})
	if err != nil {
		t.Fatalf("failed to parse token: %v", err)
	}
	if !parsedToken.Valid {
		t.Fatal("token is not valid")
	}
	claims, ok := parsedToken.Claims.(jwt.MapClaims)
	if !ok {
		t.Fatalf("unexpected token claims type: %T", parsedToken.Claims)
	}
	if claims["sub"] != expectedSub {
		t.Fatalf("unexpected sub claim: got %#v, want %q", claims["sub"], expectedSub)
	}
	expClaim, ok := claims["exp"].(float64)
	if !ok {
		t.Fatalf("exp claim missing or not numeric: %#v", claims["exp"])
	}
	expectedExp := time.Now().Unix() + int64((24 * time.Hour).Seconds())
	if int64(expClaim) < expectedExp-120 || int64(expClaim) > expectedExp+120 {
		t.Fatalf("exp claim out of range: %d", int64(expClaim))
	}
}
