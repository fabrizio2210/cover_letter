package validation

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateOptionalPublicURLEmpty(t *testing.T) {
	for _, value := range []string{"", "   "} {
		if err := ValidateOptionalPublicURL(value); err != nil {
			t.Fatalf("expected empty value %q to be accepted, got %v", value, err)
		}
	}
}

func TestValidatePublicURLValid(t *testing.T) {
	valid := []string{
		"https://example.com/jobs/123",
		"http://example.com",
		"https://jobs.lever.co/acme/123?foo=bar#frag",
		"https://8.8.8.8/path",
		"https://[2606:4700:4700::1111]/",
	}
	for _, value := range valid {
		if err := ValidatePublicURL(value); err != nil {
			t.Fatalf("expected %q to be valid, got %v", value, err)
		}
	}
}

func TestValidatePublicURLRejects(t *testing.T) {
	cases := map[string]error{
		"ftp://example.com/file":                   ErrURLScheme,
		"javascript:alert(1)":                      ErrURLScheme,
		"file:///etc/passwd":                       ErrURLScheme,
		"https://user:pass@example.com/job":        ErrURLCredentials,
		"https://user@example.com/job":             ErrURLCredentials,
		"https://localhost/job":                    ErrURLPrivateHost,
		"https://api.localhost/job":                ErrURLPrivateHost,
		"https://coverletter_backend:9090/job":     ErrURLPrivateHost,
		"https://service.internal/job":             ErrURLPrivateHost,
		"https://printer.local/job":                ErrURLPrivateHost,
		"https://127.0.0.1/job":                    ErrURLPrivateHost,
		"https://10.0.0.5/job":                     ErrURLPrivateHost,
		"https://172.16.4.1/job":                   ErrURLPrivateHost,
		"https://192.168.1.10/job":                 ErrURLPrivateHost,
		"https://169.254.169.254/latest/meta-data": ErrURLPrivateHost,
		"https://100.64.0.1/job":                   ErrURLPrivateHost,
		"https://224.0.0.1/job":                    ErrURLPrivateHost,
		"https://0.0.0.0/job":                      ErrURLPrivateHost,
		"https://[::1]/job":                        ErrURLPrivateHost,
		"https://[fc00::1]/job":                    ErrURLPrivateHost,
		"https://[fe80::1]/job":                    ErrURLPrivateHost,
		"https://[::ffff:127.0.0.1]/job":           ErrURLPrivateHost,
		"not a url":                                ErrURLInvalidFormat,
		"/relative/path":                           ErrURLInvalidFormat,
		"https:///missing-host":                    ErrURLHost,
		"https://example.com/bad space":            ErrURLInvalidFormat,
	}
	for value, expected := range cases {
		err := ValidatePublicURL(value)
		if err == nil {
			t.Fatalf("expected %q to be rejected, got nil", value)
		}
		if !errors.Is(err, expected) {
			t.Fatalf("expected %q to return %v, got %v", value, expected, err)
		}
	}
}

func TestValidatePublicURLRejectsTooLong(t *testing.T) {
	value := "https://example.com/" + strings.Repeat("a", MaxURLLength)
	if err := ValidatePublicURL(value); !errors.Is(err, ErrURLTooLong) {
		t.Fatalf("expected ErrURLTooLong, got %v", err)
	}
}
