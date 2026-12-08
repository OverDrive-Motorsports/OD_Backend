/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client_ip_middleware.go - Tells the services which client sent the request.
##
*/

package httpinbound

import (
	"net"
	"net/http"
)

// ClientIPHeader carries, from the gateway to the services, the client IP the gateway resolved.
// auth-service keys its per-IP brute-force limits on it (see its AUTH_TRUSTED_PROXIES), and must
// use the same name.
const ClientIPHeader = "X-Client-IP"

// ForwardClientIP sets ClientIPHeader to the client IP, resolved exactly as for the rate limit
// (rateLimitKey: the TCP peer, or the first untrusted X-Forwarded-For hop from the right when the
// peer is one of trustedProxies). Any value the client sent is overwritten, never extended, so a
// client cannot choose the identity the services see.
func ForwardClientIP(trustedProxies []*net.IPNet, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(ClientIPHeader, rateLimitKey(r, trustedProxies))
		next.ServeHTTP(w, r)
	})
}
