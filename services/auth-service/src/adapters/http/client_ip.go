/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client_ip.go - Identifies the client a request comes from, for the brute-force limits.
##
*/

package httpadapter

import (
	"fmt"
	"net"
	"net/http"
	"overdrive/services/auth-service/src/core/domain"
	"strings"
)

// ClientIPHeader carries the client IP resolved by the gateway (gateway ForwardClientIP, which
// overwrites any value the client sent). Both sides must use the same name.
const ClientIPHeader = "X-Client-IP"

// WithClientIP stores the client IP in the request context (domain.WithClientIP). It is the TCP
// peer, unless the peer is one of trustedProxies (the gateway) and sent a valid ClientIPHeader:
// then it is that header. Anyone else's header is ignored, so a client reaching the service
// directly cannot choose the identity its attempts are counted under.
func WithClientIP(trustedProxies []*net.IPNet, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(domain.WithClientIP(r.Context(), clientIP(r, trustedProxies))))
	})
}

// clientIP resolves the client IP of r, see WithClientIP.
func clientIP(r *http.Request, trustedProxies []*net.IPNet) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	peerIP := net.ParseIP(peer)
	if peerIP == nil || !containsIP(trustedProxies, peerIP) {
		return peer
	}
	values := r.Header.Values(ClientIPHeader)
	if len(values) != 1 {
		return peer
	}
	forwarded := net.ParseIP(strings.TrimSpace(values[0]))
	if forwarded == nil {
		return peer
	}
	return forwarded.String()
}

func containsIP(networks []*net.IPNet, ip net.IP) bool {
	for _, network := range networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// ParseTrustedProxies parses AUTH_TRUSTED_PROXIES: comma-separated IPs or CIDRs of the peers
// (the gateway) whose ClientIPHeader is trusted. Empty means none.
func ParseTrustedProxies(raw string) ([]*net.IPNet, error) {
	var networks []*net.IPNet
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if !strings.Contains(entry, "/") {
			ip := net.ParseIP(entry)
			if ip == nil {
				return nil, fmt.Errorf("AUTH_TRUSTED_PROXIES: invalid entry %q", entry)
			}
			if ip.To4() != nil {
				entry += "/32"
			} else {
				entry += "/128"
			}
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("AUTH_TRUSTED_PROXIES: invalid entry %q", entry)
		}
		networks = append(networks, network)
	}
	return networks, nil
}
