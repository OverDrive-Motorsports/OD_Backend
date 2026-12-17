/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client_ip_middleware_test.go - Tests of the client IP forwarded to the services.
##
*/

package httpinbound

import (
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"overdrive/gateway/internal/core/domain"
)

// TestForwardClientIP proves the forwarded client IP is the TCP peer without a trusted proxy,
// the first untrusted X-Forwarded-For hop from the right behind one, and that a client-sent
// X-Client-IP is replaced, never trusted.
func TestForwardClientIP(t *testing.T) {
	_, proxy, _ := net.ParseCIDR("10.0.0.0/8")
	trusted := []*net.IPNet{proxy}
	cases := []struct {
		name, remoteAddr, xff, spoofed, want string
	}{
		{"direct client", "203.0.113.7:4321", "", "", "203.0.113.7"},
		{"direct client spoofing", "203.0.113.7:4321", "198.51.100.1", "198.51.100.1", "203.0.113.7"},
		{"behind a trusted proxy", "10.0.0.2:80", "198.51.100.1, 203.0.113.9", "", "203.0.113.9"},
		{"behind a trusted proxy, spoofing", "10.0.0.2:80", "198.51.100.1, 203.0.113.9", "1.2.3.4", "203.0.113.9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			handler := ForwardClientIP(trusted, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = r.Header.Values(ClientIPHeader)
			}))
			req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.spoofed != "" {
				req.Header.Add(ClientIPHeader, tc.spoofed)
				req.Header.Add(ClientIPHeader, tc.spoofed)
			}
			handler.ServeHTTP(httptest.NewRecorder(), req)

			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("%s = %q, want exactly [%q]", ClientIPHeader, got, tc.want)
			}
		})
	}
}

// TestNewHandler_ForwardsClientIPUpstream proves, through the real gateway handler and reverse
// proxy, that the upstream service receives the gateway-resolved client IP and not the one the
// client wrote in X-Client-IP.
func TestNewHandler_ForwardsClientIPUpstream(t *testing.T) {
	var got []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Values(ClientIPHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	upstreamURL, _ := url.Parse(upstream.URL)

	handler, err := newTestHandler(t, []domain.Route{
		{Prefix: "/v1/auth/login", UpstreamPrefix: "/login", Targets: []*url.URL{upstreamURL}, Access: domain.AccessPublic},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	req.RemoteAddr = "203.0.113.7:4321"
	req.Header.Set(ClientIPHeader, "198.51.100.1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || len(got) != 1 || got[0] != "203.0.113.7" {
		t.Fatalf("status %d, upstream %s = %q; want 200 and [203.0.113.7]", rec.Code, ClientIPHeader, got)
	}
}
