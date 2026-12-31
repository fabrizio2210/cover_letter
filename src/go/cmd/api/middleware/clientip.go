package middleware

import (
	"fmt"
	"net"
	"strings"

	"github.com/gin-gonic/gin"
)

// ConfigureTrustedProxies installs the explicit proxy allow-list used by Gin
// when deriving a client IP from forwarding headers. An empty list trusts no
// proxy, so RemoteAddr is used.
func ConfigureTrustedProxies(engine *gin.Engine, raw string) error {
	proxies := make([]string, 0)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			if _, _, err := net.ParseCIDR(entry); err != nil {
				return fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q", entry)
			}
		} else if net.ParseIP(entry) == nil {
			return fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q", entry)
		}
		proxies = append(proxies, entry)
	}
	return engine.SetTrustedProxies(proxies)
}

// ClientIP returns the request client address after applying Gin's configured
// trusted-proxy rules.
func ClientIP(c *gin.Context) string {
	return c.ClientIP()
}
