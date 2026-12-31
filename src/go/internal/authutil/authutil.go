package authutil

import (
	"crypto/sha256"
	"encoding/hex"
	"net/mail"
	"strings"
)

const (
	maxEmailLength     = 254
	maxLocalPartLength = 64
)

// NormalizeEmail trims and lowercases an address and verifies that it is a
// single bare mailbox address.
func NormalizeEmail(raw string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" || len(normalized) > maxEmailLength {
		return "", false
	}

	at := strings.LastIndex(normalized, "@")
	if at <= 0 || at == len(normalized)-1 || at > maxLocalPartLength {
		return "", false
	}

	parsed, err := mail.ParseAddress(normalized)
	if err != nil || parsed.Name != "" || parsed.Address != normalized {
		return "", false
	}

	return normalized, true
}

// UserID derives the canonical per-user identifier from an email address.
func UserID(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	digest := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(digest[:16])
}
