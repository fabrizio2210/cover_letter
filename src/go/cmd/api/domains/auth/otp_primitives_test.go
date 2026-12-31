package auth

import (
	"encoding/base64"
	"regexp"
	"testing"
)

func TestOTPGenerationUsesRequiredShapes(t *testing.T) {
	seenCodes := make(map[string]struct{})
	for i := 0; i < 100; i++ {
		code, err := randomOTPCode()
		if err != nil {
			t.Fatalf("code: %v", err)
		}
		if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(code) {
			t.Fatalf("invalid code %q", code)
		}
		seenCodes[code] = struct{}{}
	}
	if len(seenCodes) < 2 {
		t.Fatal("code generator is not varying")
	}

	id, err := randomOTPChallengeID()
	if err != nil || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("invalid challenge id %q: %v", id, err)
	}
	token, err := randomOTPLinkToken()
	if err != nil {
		t.Fatalf("link token: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Fatalf("token is not raw base64url of 32 bytes: %q (%v)", token, err)
	}
}

func TestAppBaseURLValidation(t *testing.T) {
	valid := map[string]string{
		"https://coverletter.example.com/": "https://coverletter.example.com",
		"http://localhost:4200":            "http://localhost:4200",
		"https://example.com/base/":        "https://example.com/base",
	}
	for input, expected := range valid {
		got, ok := normalizeAppBaseURL(input)
		if !ok || got != expected {
			t.Fatalf("normalizeAppBaseURL(%q) = %q, %v; want %q", input, got, ok, expected)
		}
	}
	for _, input := range []string{"", "example.com", "ftp://example.com", "https://example.com?x=1", "https://example.com/#frag", "https://user:pass@example.com"} {
		if got, ok := normalizeAppBaseURL(input); ok {
			t.Fatalf("normalizeAppBaseURL(%q) unexpectedly succeeded: %q", input, got)
		}
	}
}

func TestOTPMACsAreDomainSeparated(t *testing.T) {
	key := deriveOTPKey([]byte("secret"))
	emailMAC := keyedOTPValue(key, "email", "owner@example.com")
	linkMAC := keyedOTPValue(key, "link", "owner@example.com")
	if emailMAC == linkMAC {
		t.Fatal("email and link domains collided")
	}
	otherKey := deriveOTPKey([]byte("other-secret"))
	if keyedOTPValue(otherKey, "email", "owner@example.com") == emailMAC {
		t.Fatal("MAC key is not bound to JWT secret")
	}
}
