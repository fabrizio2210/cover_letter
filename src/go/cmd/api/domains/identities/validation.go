package identities

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultMaxIdentitiesPerUser      = 10
	defaultMaxPreferencesPerIdentity = 20

	maxIdentityNameLen        = 100
	maxIdentityDescriptionLen = 4000
	maxIdentityRoles          = 15
	minIdentityRoleLen        = 2
	maxIdentityRoleLen        = 80

	maxPreferenceKeyLen      = 64
	maxPreferenceGuidanceLen = 500
	maxPreferenceWeight      = 10.0
)

type identityPreference struct {
	Key      string  `json:"key"`
	Guidance string  `json:"guidance"`
	Weight   float64 `json:"weight"`
	Enabled  bool    `json:"enabled"`
}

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

func resolveMaxPreferencesPerIdentity() int {
	raw := strings.TrimSpace(os.Getenv("MAX_PREFERENCES_PER_IDENTITY"))
	if raw == "" {
		return defaultMaxPreferencesPerIdentity
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultMaxPreferencesPerIdentity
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

// normalizeIdentityPreferences validates and normalizes preference payloads.
func normalizeIdentityPreferences(prefs []identityPreference) ([]identityPreference, error) {
	limit := resolveMaxPreferencesPerIdentity()
	if len(prefs) > limit {
		return nil, fmt.Errorf("Maximum of %d preferences allowed", limit)
	}

	normalized := make([]identityPreference, 0, len(prefs))
	seen := make(map[string]struct{}, len(prefs))
	for _, pref := range prefs {
		key := strings.TrimSpace(pref.Key)
		if key == "" {
			return nil, errors.New("Preference key is required")
		}
		if utf8.RuneCountInString(key) > maxPreferenceKeyLen {
			return nil, fmt.Errorf("Preference key must be at most %d characters", maxPreferenceKeyLen)
		}
		if !isSafePreferenceKey(key) {
			return nil, errors.New("Preference key contains invalid characters")
		}
		if _, exists := seen[key]; exists {
			return nil, errors.New("Duplicate preference key")
		}
		seen[key] = struct{}{}

		if utf8.RuneCountInString(pref.Guidance) > maxPreferenceGuidanceLen {
			return nil, fmt.Errorf("Preference guidance must be at most %d characters", maxPreferenceGuidanceLen)
		}
		if math.IsNaN(pref.Weight) || math.IsInf(pref.Weight, 0) || pref.Weight < 0 || pref.Weight > maxPreferenceWeight {
			return nil, fmt.Errorf("Preference weight must be between 0 and %.0f", maxPreferenceWeight)
		}

		normalized = append(normalized, identityPreference{
			Key:      key,
			Guidance: pref.Guidance,
			Weight:   pref.Weight,
			Enabled:  pref.Enabled,
		})
	}
	return normalized, nil
}

func isSafePreferenceKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}
