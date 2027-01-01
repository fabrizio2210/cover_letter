package identities

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxIdentitiesPerUser = 10

	maxIdentityNameLen        = 100
	maxIdentityDescriptionLen = 4000
	maxIdentityRoles          = 15
	minIdentityRoleLen        = 2
	maxIdentityRoleLen        = 80
)

func resolveMaxIdentitiesPerUser() int {
	raw := strings.TrimSpace(os.Getenv("MAX_IDENTITIES_PER_USER"))
	if raw == "" {
		return defaultMaxIdentitiesPerUser
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultMaxIdentitiesPerUser
	}
	return value
}

func validateIdentityName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("Identity name is required")
	}
	if utf8.RuneCountInString(name) > maxIdentityNameLen {
		return "", fmt.Errorf("Identity name must be at most %d characters", maxIdentityNameLen)
	}
	return name, nil
}

func validateIdentityDescription(raw string) error {
	if utf8.RuneCountInString(raw) > maxIdentityDescriptionLen {
		return fmt.Errorf("Identity description must be at most %d characters", maxIdentityDescriptionLen)
	}
	return nil
}

// normalizeIdentityRoles trims roles, enforces per-entry length limits, and
// deduplicates case-insensitively while preserving the first occurrence order.
func normalizeIdentityRoles(roles []string) ([]string, error) {
	if len(roles) > maxIdentityRoles {
		return nil, fmt.Errorf("Maximum of %d roles allowed", maxIdentityRoles)
	}

	normalized := make([]string, 0, len(roles))
	seen := make(map[string]struct{}, len(roles))
	for _, raw := range roles {
		role := strings.TrimSpace(raw)
		length := utf8.RuneCountInString(role)
		if length < minIdentityRoleLen || length > maxIdentityRoleLen {
			return nil, fmt.Errorf("Each role must be between %d and %d characters", minIdentityRoleLen, maxIdentityRoleLen)
		}
		key := strings.ToLower(role)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, role)
	}
	return normalized, nil
}
