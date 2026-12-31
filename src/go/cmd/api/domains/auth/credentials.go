package auth

import (
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/fabrizio2210/cover_letter/src/go/internal/authutil"
)

var errInvalidCredentialsConfig = errors.New("invalid AUTH_USERS_JSON")

// loadPasswordCredentials parses the optional emergency-password map. A nil
// map without an error means password login is disabled.
func loadPasswordCredentials() (map[string]string, error) {
	raw := strings.TrimSpace(os.Getenv("AUTH_USERS_JSON"))
	if raw == "" {
		return nil, nil
	}
	if !strings.HasPrefix(raw, "{") {
		return nil, errInvalidCredentialsConfig
	}

	var entries map[string]string
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, errInvalidCredentialsConfig
	}

	normalized := make(map[string]string, len(entries))
	for rawEmail, password := range entries {
		email, ok := authutil.NormalizeEmail(rawEmail)
		if !ok {
			return nil, errInvalidCredentialsConfig
		}
		if _, exists := normalized[email]; exists {
			return nil, errInvalidCredentialsConfig
		}
		normalized[email] = password
	}
	return normalized, nil
}
