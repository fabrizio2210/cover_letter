package auth

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	minimumJWTSecretBytes = 32
	placeholderJWTSecret  = "change_this_secret"
	devFallbackJWTSecret  = "change_this_secret"
	devFallbackAdminKey   = "change_this_admin_secret"
)

type RuntimeSecrets struct {
	JWTSecret      []byte
	AdminJWTSecret []byte
}

// LoadRuntimeSecrets validates the signing secrets before the API starts.
// Production is the default and fails closed unless all secrets are strong and
// distinct. Development/test must be selected explicitly with APP_ENV.
func LoadRuntimeSecrets() (RuntimeSecrets, error) {
	return loadRuntimeSecrets(os.Getenv)
}

func loadRuntimeSecrets(getenv func(string) string) (RuntimeSecrets, error) {
	environment := strings.ToLower(strings.TrimSpace(getenv("APP_ENV")))
	allowWeakSecrets := environment == "dev" || environment == "development" || environment == "test"
	jwtSecret := getenv("JWT_SECRET")
	adminJWTSecret := getenv("ADMIN_JWT_SECRET")

	if allowWeakSecrets {
		if jwtSecret == "" {
			jwtSecret = devFallbackJWTSecret
		}
		if adminJWTSecret == "" {
			adminJWTSecret = devFallbackAdminKey
		}
		return RuntimeSecrets{JWTSecret: []byte(jwtSecret), AdminJWTSecret: []byte(adminJWTSecret)}, nil
	}

	if err := validateProductionSecret("JWT_SECRET", jwtSecret); err != nil {
		return RuntimeSecrets{}, err
	}
	if err := validateProductionSecret("ADMIN_JWT_SECRET", adminJWTSecret); err != nil {
		return RuntimeSecrets{}, err
	}
	if jwtSecret == adminJWTSecret {
		return RuntimeSecrets{}, errors.New("JWT_SECRET and ADMIN_JWT_SECRET must be different")
	}
	return RuntimeSecrets{JWTSecret: []byte(jwtSecret), AdminJWTSecret: []byte(adminJWTSecret)}, nil
}

func validateProductionSecret(name, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s must be set", name)
	}
	if value == placeholderJWTSecret {
		return fmt.Errorf("%s must not use the placeholder value", name)
	}
	if len(value) < minimumJWTSecretBytes {
		return fmt.Errorf("%s must be at least %d bytes", name, minimumJWTSecretBytes)
	}
	return nil
}
