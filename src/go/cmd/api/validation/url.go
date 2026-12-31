package validation

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

const MaxURLLength = 2048

var (
	ErrURLTooLong       = errors.New("url exceeds maximum length")
	ErrURLScheme        = errors.New("url scheme must be http or https")
	ErrURLCredentials   = errors.New("url must not contain credentials")
	ErrURLHost          = errors.New("url must contain a host")
	ErrURLPrivateHost   = errors.New("url host must be publicly routable")
	ErrURLInvalidFormat = errors.New("url is not a valid absolute URL")
)

var blockedCIDRs = func() []*net.IPNet {
	raw := []string{
		"0.0.0.0/8",
		"100.64.0.0/10",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"240.0.0.0/4",
		"255.255.255.255/32",
		"2001:db8::/32",
		"64:ff9b::/96",
	}
	nets := make([]*net.IPNet, 0, len(raw))
	for _, cidr := range raw {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil {
			nets = append(nets, network)
		}
	}
	return nets
}()

var blockedHostSuffixes = []string{
	".localhost",
	".local",
	".localdomain",
	".internal",
	".home.arpa",
	".lan",
	".intranet",
	".corp",
	".private",
	".test",
	".invalid",
	".example",
}

// ValidateOptionalPublicURL validates a URL field that may be left empty.
func ValidateOptionalPublicURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return ValidatePublicURL(strings.TrimSpace(raw))
}

// ValidatePublicURL enforces the API write contract for user-supplied URLs:
// absolute http/https only, bounded length, no credentials, and no
// private/internal hosts or IP literals.
func ValidatePublicURL(raw string) error {
	if len(raw) > MaxURLLength {
		return ErrURLTooLong
	}
	if strings.ContainsAny(raw, "\r\n\t ") {
		return ErrURLInvalidFormat
	}

	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() {
		return ErrURLInvalidFormat
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: %q", ErrURLScheme, parsed.Scheme)
	}
	if parsed.Opaque != "" {
		return ErrURLInvalidFormat
	}
	if parsed.User != nil {
		return ErrURLCredentials
	}

	host := parsed.Hostname()
	if host == "" {
		return ErrURLHost
	}
	if strings.Contains(host, "%") {
		return ErrURLPrivateHost
	}

	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return ErrURLPrivateHost
		}
		return nil
	}

	normalized := strings.ToLower(strings.TrimSuffix(host, "."))
	if normalized == "" {
		return ErrURLHost
	}
	if normalized == "localhost" {
		return ErrURLPrivateHost
	}
	for _, suffix := range blockedHostSuffixes {
		if strings.HasSuffix(normalized, suffix) {
			return ErrURLPrivateHost
		}
	}
	// Reject single-label hostnames (Docker service names, intranet hosts).
	if !strings.Contains(normalized, ".") {
		return ErrURLPrivateHost
	}

	return nil
}

func isPublicIP(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() ||
		!ip.IsGlobalUnicast() {
		return false
	}
	for _, network := range blockedCIDRs {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}
