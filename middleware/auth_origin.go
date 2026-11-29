package middleware

import (
	"crypto/subtle"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// SameOriginBrowserRequest protects automatic credential issuance even when
// cookie security is disabled for local development. Trusted sibling origins
// do not qualify; only the origin serving this gateway may issue this request.
func SameOriginBrowserRequest() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin, ok := requestBrowserOrigin(c.Request)
		scheme := "http"
		if c.Request.TLS != nil || common.SessionCookieSecure {
			scheme = "https"
		}
		// Accept TLS termination metadata only from the configured proxy peer.
		// This also covers public aliases whose host differs from ServerAddress.
		forwardedProto := c.Request.Header.Values("X-Forwarded-Proto")
		if scheme == "http" && len(forwardedProto) == 1 && strings.TrimSpace(forwardedProto[0]) == "https" {
			peer, peerErr := netip.ParseAddr(c.RemoteIP())
			proxies, _, proxyErr := common.ResolveTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
			if peerErr == nil && proxyErr == nil {
				for _, proxy := range proxies {
					prefix, err := netip.ParsePrefix(proxy)
					if err == nil && prefix.Contains(peer.Unmap()) {
						scheme = "https"
						break
					}
					address, err := netip.ParseAddr(proxy)
					if err == nil && address.Unmap() == peer.Unmap() {
						scheme = "https"
						break
					}
				}
			}
		}
		// TLS may terminate at a reverse proxy. The configured public address
		// can require HTTPS for this exact host, but never authorize another host.
		if configured, err := url.Parse(system_setting.ServerAddress); err == nil &&
			configured.Scheme == "https" && strings.EqualFold(configured.Host, c.Request.Host) {
			scheme = "https"
		}
		expected, err := common.NormalizeOrigin(scheme + "://" + c.Request.Host)
		fetchSite := c.GetHeader("Sec-Fetch-Site")
		if !ok || err != nil || origin != expected || (fetchSite != "" && fetchSite != "same-origin") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false, "code": "AUTH_ORIGIN_FORBIDDEN", "message": "request origin is not allowed",
			})
			return
		}
		c.Next()
	}
}

// SessionCookieOriginGuard protects cookie-authenticated refresh/logout
// endpoints when secure cookie mode is enabled. In insecure local development
// mode it preserves the legacy behavior and intentionally performs no Origin
// validation. It never adds CORS response headers and must not be installed on
// relay routes.
func SessionCookieOriginGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !common.SessionCookieSecure {
			c.Next()
			return
		}
		origin, ok := requestBrowserOrigin(c.Request)
		if !ok || !isAllowedSessionOrigin(c.Request, origin) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "AUTH_ORIGIN_FORBIDDEN",
				"message": "request origin is not allowed",
			})
			return
		}
		c.Next()
	}
}

func requestBrowserOrigin(request *http.Request) (string, bool) {
	originValues := request.Header.Values("Origin")
	if len(originValues) > 1 {
		return "", false
	}
	if len(originValues) == 1 {
		if strings.Contains(originValues[0], ",") {
			return "", false
		}
		origin, err := common.NormalizeOrigin(originValues[0])
		return origin, err == nil
	}
	refererValues := request.Header.Values("Referer")
	if len(refererValues) != 1 {
		return "", false
	}
	referer, err := url.Parse(strings.TrimSpace(refererValues[0]))
	if err != nil || referer.Scheme == "" || referer.Host == "" || referer.User != nil {
		return "", false
	}
	origin, err := common.NormalizeOrigin(referer.Scheme + "://" + referer.Host)
	return origin, err == nil
}

func isAllowedSessionOrigin(request *http.Request, origin string) bool {
	requestScheme := "http"
	if request.TLS != nil {
		requestScheme = "https"
	}
	requestOrigin, err := common.NormalizeOrigin(requestScheme + "://" + request.Host)
	if err == nil && subtle.ConstantTimeCompare([]byte(origin), []byte(requestOrigin)) == 1 {
		return true
	}
	for _, trustedOrigin := range common.SessionCookieTrustedURLs {
		if subtle.ConstantTimeCompare([]byte(origin), []byte(trustedOrigin)) == 1 {
			return true
		}
	}
	return false
}
