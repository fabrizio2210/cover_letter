package auth

import (
	"strings"
	"testing"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadRuntimeSecretsFailsClosedByDefault(t *testing.T) {
	longJWT := strings.Repeat("j", 32)
	longAdmin := strings.Repeat("a", 32)
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "missing both"},
		{name: "missing admin", env: map[string]string{"JWT_SECRET": longJWT}},
		{name: "missing user", env: map[string]string{"ADMIN_JWT_SECRET": longAdmin}},
		{name: "short user", env: map[string]string{"JWT_SECRET": "short", "ADMIN_JWT_SECRET": longAdmin}},
		{name: "short admin", env: map[string]string{"JWT_SECRET": longJWT, "ADMIN_JWT_SECRET": "short"}},
		{name: "placeholder", env: map[string]string{"JWT_SECRET": placeholderJWTSecret, "ADMIN_JWT_SECRET": longAdmin}},
		{name: "whitespace", env: map[string]string{"JWT_SECRET": strings.Repeat(" ", 40), "ADMIN_JWT_SECRET": longAdmin}},
		{name: "same secrets", env: map[string]string{"JWT_SECRET": longJWT, "ADMIN_JWT_SECRET": longJWT}},
		{name: "unknown environment remains production", env: map[string]string{"APP_ENV": "staging", "JWT_SECRET": "short", "ADMIN_JWT_SECRET": longAdmin}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadRuntimeSecrets(envLookup(tc.env)); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestLoadRuntimeSecretsAcceptsValidProductionSecrets(t *testing.T) {
	env := map[string]string{
		"APP_ENV":          "production",
		"JWT_SECRET":       strings.Repeat("j", 32),
		"ADMIN_JWT_SECRET": strings.Repeat("a", 32),
	}
	secrets, err := loadRuntimeSecrets(envLookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(secrets.JWTSecret) != env["JWT_SECRET"] || string(secrets.AdminJWTSecret) != env["ADMIN_JWT_SECRET"] {
		t.Fatal("loaded secrets do not match environment")
	}
}

func TestLoadRuntimeSecretsAllowsExplicitDevelopmentFallback(t *testing.T) {
	for _, environment := range []string{"development", "dev", "test"} {
		t.Run(environment, func(t *testing.T) {
			secrets, err := loadRuntimeSecrets(envLookup(map[string]string{"APP_ENV": environment}))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(secrets.JWTSecret) == 0 || len(secrets.AdminJWTSecret) == 0 {
				t.Fatal("development fallback secrets must be non-empty")
			}
			if string(secrets.JWTSecret) == string(secrets.AdminJWTSecret) {
				t.Fatal("development fallback secrets must remain distinct")
			}
		})
	}
}
