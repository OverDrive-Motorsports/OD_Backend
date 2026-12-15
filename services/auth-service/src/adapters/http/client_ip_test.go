/**
##
## OverDrive 2026
## All Technical rights reserved
##
## client_ip_test.go - Tests of the client identification and of the brute-force 429s.
##
*/

package httpadapter

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/adapters/throttle"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/usecases"
)

func mustTrusted(t *testing.T, raw string) []*net.IPNet {
	t.Helper()
	networks, err := ParseTrustedProxies(raw)
	if err != nil {
		t.Fatal(err)
	}
	return networks
}

// TestWithClientIP proves the client IP is the X-Client-IP header only when the TCP peer is a
// trusted proxy and sent exactly one valid IP; otherwise it is the peer.
func TestWithClientIP(t *testing.T) {
	trusted := mustTrusted(t, "172.16.0.0/12")
	cases := []struct {
		name, remoteAddr string
		header           []string
		want             string
	}{
		{"gateway forwards the client", "172.18.0.5:51000", []string{"203.0.113.7"}, "203.0.113.7"},
		{"gateway forwards an IPv6 client", "172.18.0.5:51000", []string{"2001:db8::1"}, "2001:db8::1"},
		{"untrusted peer spoofing", "203.0.113.7:4321", []string{"198.51.100.1"}, "203.0.113.7"},
		{"trusted peer without header", "172.18.0.5:51000", nil, "172.18.0.5"},
		{"trusted peer, invalid header", "172.18.0.5:51000", []string{"not-an-ip"}, "172.18.0.5"},
		{"trusted peer, two headers", "172.18.0.5:51000", []string{"203.0.113.7", "198.51.100.1"}, "172.18.0.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			handler := WithClientIP(trusted, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = domain.ClientIPFrom(r.Context())
			}))
			req := httptest.NewRequest(http.MethodPost, "/login", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, value := range tc.header {
				req.Header.Add(ClientIPHeader, value)
			}
			handler.ServeHTTP(httptest.NewRecorder(), req)
			if got != tc.want {
				t.Fatalf("client IP = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestParseTrustedProxies proves IPs, CIDRs and blanks are accepted and garbage refused.
func TestParseTrustedProxies(t *testing.T) {
	networks := mustTrusted(t, " 10.0.0.0/8, 192.0.2.7 ,, ::1 ")
	if len(networks) != 3 || !networks[1].Contains(net.ParseIP("192.0.2.7")) || networks[1].Contains(net.ParseIP("192.0.2.8")) {
		t.Fatalf("networks = %v", networks)
	}
	if networks := mustTrusted(t, ""); len(networks) != 0 {
		t.Fatalf("empty: %v", networks)
	}
	for _, bad := range []string{"gateway", "10.0.0.0/33", "1.2.3"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// TestWriteThrottledErr proves a TooManyAttemptsError is a 429 RATE_LIMIT_EXCEEDED with
// Retry-After in whole seconds, rounded up and at least 1, on login, refresh, logout and both
// registration routes.
func TestWriteThrottledErr(t *testing.T) {
	for wait, want := range map[time.Duration]string{1500 * time.Millisecond: "2", time.Millisecond: "1", 15 * time.Minute: "900"} {
		throttled := &domain.TooManyAttemptsError{RetryAfter: wait}
		usecase := &fakeAuthUseCase{loginErr: throttled, refreshErr: throttled, logoutErr: throttled, registerErr: throttled, oauthErr: throttled}
		router := NewRouter(NewHealthController(nil), NewSessionController(nil), NewAuthController(usecase), usecase)
		for path, body := range map[string]string{
			"/login":                 `{"email":"a@b.com","password":"password123"}`,
			"/refresh":               `{"sessionId":"s1","refreshToken":"rt"}`,
			"/logout":                `{"sessionId":"s1","refreshToken":"rt"}`,
			"/register":              `{"email":"a@b.com","password":"password123","username":"max"}`,
			"/oauth/google/register": `{"code":"c","state":"s","codeVerifier":"v","username":"max"}`,
		} {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != want {
				t.Fatalf("%s (%v): status %d Retry-After %q, want 429 / %s", path, wait, rec.Code, rec.Header().Get("Retry-After"), want)
			}
			if env := decodeErrorEnvelope(t, rec.Body.Bytes()); env.Error.Code != "RATE_LIMIT_EXCEEDED" {
				t.Fatalf("%s: code %q", path, env.Error.Code)
			}
		}
	}
}

// TestLoginBruteForce_EndToEnd runs failed logins through the client identification, the real
// router, the throttled use case and real limiters with the production policies' shape: after
// the free attempts the account answers 429, for an unknown email exactly as for any other
// (no enumeration), a fresh IP does not lift the account's delay, and a client reaching the
// service directly cannot dodge its IP limit by writing X-Client-IP.
func TestLoginBruteForce_EndToEnd(t *testing.T) {
	newServer := func(t *testing.T) http.Handler {
		accounts, err := throttle.NewLimiter(throttle.Policy{FreeAttempts: 5, BaseDelay: time.Second, MaxDelay: 15 * time.Minute, Forget: time.Hour, MaxKeys: 100})
		if err != nil {
			t.Fatal(err)
		}
		ips, err := throttle.NewLimiter(throttle.Policy{FreeAttempts: 30, BaseDelay: time.Second, MaxDelay: 15 * time.Minute, Forget: time.Hour, MaxKeys: 100})
		if err != nil {
			t.Fatal(err)
		}
		registrations, err := throttle.NewLimiter(throttle.Policy{FreeAttempts: 5, BaseDelay: time.Minute, MaxDelay: time.Hour, Forget: 24 * time.Hour, MaxKeys: 100})
		if err != nil {
			t.Fatal(err)
		}
		uc := usecases.NewThrottledAuthUseCase(&fakeAuthUseCase{loginErr: domain.ErrInvalidCredentials}, accounts, ips, registrations, func(string, ...any) {})
		router := NewRouter(NewHealthController(nil), NewSessionController(nil), NewAuthController(uc), uc)
		return WithClientIP(mustTrusted(t, "172.16.0.0/12"), router)
	}
	login := func(handler http.Handler, peer, forwarded, email string) int {
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"`+email+`","password":"wrong-password"}`))
		req.RemoteAddr = peer
		if forwarded != "" {
			req.Header.Set(ClientIPHeader, forwarded)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}
	const gateway = "172.18.0.5:51000"

	t.Run("per account", func(t *testing.T) {
		handler := newServer(t)
		for _, email := range []string{"existing@example.com", "nobody@example.com"} {
			for i := 0; i < 6; i++ {
				if code := login(handler, gateway, "203.0.113.7", email); code != http.StatusUnauthorized {
					t.Fatalf("%s attempt %d: %d, want 401", email, i+1, code)
				}
			}
			if code := login(handler, gateway, "203.0.113.7", email); code != http.StatusTooManyRequests {
				t.Fatalf("%s 7th attempt: %d, want 429", email, code)
			}
			if code := login(handler, gateway, "198.51.100.99", email); code != http.StatusTooManyRequests {
				t.Fatalf("%s from another IP: %d, want 429 (the account delay is per account)", email, code)
			}
		}
	})

	t.Run("per ip, spoofing ignored", func(t *testing.T) {
		handler := newServer(t)
		for i := 0; i < 31; i++ {
			email := "victim" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "@example.com"
			if code := login(handler, "203.0.113.7:4000", "10.9.9."+string(rune('0'+i%10)), email); code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: %d, want 401", i+1, code)
			}
		}
		if code := login(handler, "203.0.113.7:4000", "10.1.2.3", "fresh@example.com"); code != http.StatusTooManyRequests {
			t.Fatalf("32nd attempt from the same direct client: %d, want 429", code)
		}
		if code := login(handler, gateway, "198.51.100.1", "fresh@example.com"); code != http.StatusUnauthorized {
			t.Fatalf("another client: %d, want 401", code)
		}
	})
}
