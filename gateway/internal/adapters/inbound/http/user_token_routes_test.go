/**
##
## OverDrive 2026
## All Technical rights reserved
##
## user_token_routes_test.go - Tests the per-route choice between the gateway token and a user JWT.
##
*/

package httpinbound

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"overdrive/gateway/internal/adapters/outbound/auth"
	"overdrive/gateway/internal/core/domain"
	"overdrive/gateway/internal/core/usecases"
	"overdrive/shared/authjwt"
)

// userJWTSigner plays auth-service in these tests; the gateway is only given userJWTPublicKey.
var userJWTSigner, userJWTPublicKey = newTestKeyPair()

func newTestKeyPair() (*authjwt.Signer, string) {
	private, public := authjwt.GenerateKey()
	signer, err := authjwt.NewSigner(private)
	if err != nil {
		panic(err)
	}
	return signer, public
}

// gatewayTestToken is the static gateway token of the test handlers.
const gatewayTestToken = "static-gateway-token"

// signTestJWT signs an access token for user-1 valid for ttl (negative = expired).
// leaves the claim out, like the tokens issued before roles existed.
func signTestJWT(t *testing.T, role string, ttl time.Duration) string {
	t.Helper()
	token, err := userJWTSigner.Sign(authjwt.Claims{UserID: "user-1", Role: role}, time.Now(), ttl)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return token
}

// newTestHandler builds the real gateway handler with the real token validators.
func newTestHandler(t *testing.T, routes []domain.Route) (http.Handler, error) {
	t.Helper()
	userValidator, err := auth.NewUserTokenValidator(userJWTPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return NewHandler(
		routes, map[string][]*url.URL{}, 1000, 1000, nil,
		usecases.NewCheckHealthUseCase(),
		usecases.NewAuthorizeUserRequestUseCase(userValidator),
		usecases.NewAuthorizeAdminRequestUseCase(auth.NewStaticTokenValidator(gatewayTestToken), userValidator),
	)
}

// TestNewHandler_RouteAccess proves each access policy end to end through the router: public
// routes need no token; user routes accept any role's JWT and refuse the gateway token; admin
// routes accept an admin JWT or the gateway token and answer 403 to a user JWT. Public auth
// routes are an allow-list under a user-only parent, so the sessions, the upstream /health and
// any path dodging the allow-list (encoded slash) fail closed with 401 instead of reaching the
// service unauthenticated. The upstream receives the caller's Authorization header unchanged so
// it can re-verify the JWT itself, and the query string (the token of a verification link).
func TestNewHandler_RouteAccess(t *testing.T) {
	var gotAuthorization, gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthorization = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	upstreamURL, _ := url.Parse(upstream.URL)
	targets := []*url.URL{upstreamURL}

	handler, err := newTestHandler(t, []domain.Route{
		{Prefix: "/v1/auth", Targets: targets, Access: domain.AccessUser},
		{Prefix: "/v1/auth/login", UpstreamPrefix: "/login", Targets: targets, Access: domain.AccessPublic},
		{Prefix: "/v1/auth/oauth", UpstreamPrefix: "/oauth", Targets: targets, Access: domain.AccessPublic},
		{Prefix: "/v1/auth/logout", UpstreamPrefix: "/logout", Targets: targets, Access: domain.AccessPublic},
		{Prefix: "/v1/auth/verify-email", UpstreamPrefix: "/verify-email", Targets: targets, Access: domain.AccessPublic},
		{Prefix: "/v1/presets", UpstreamPrefix: "/presets", Targets: targets, Access: domain.AccessUser},
		{Prefix: "/v1/race-data", Targets: targets, Access: domain.AccessUser},
		{Prefix: "/v1/ingestion", Targets: targets, Access: domain.AccessAdmin},
	})
	if err != nil {
		t.Fatal(err)
	}
	userJWT := "Bearer " + signTestJWT(t, "user", time.Minute)
	// What an access token looked like before the key pair: HS256 with a shared secret.
	sharedSecretJWT, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": "user-1", "role": "admin", "exp": time.Now().Add(time.Minute).Unix()}).SignedString([]byte("the-old-shared-secret-0123456789abcdef"))
	legacyJWT := "Bearer " + sharedSecretJWT
	adminJWT := "Bearer " + signTestJWT(t, "admin", time.Minute)
	static := "Bearer " + gatewayTestToken

	cases := []struct {
		name, method, path, authorization string
		want                              int
		wantUpstream                      string
	}{
		{"login without token", http.MethodPost, "/v1/auth/login", "", http.StatusOK, "/login"},
		{"oauth providers without token", http.MethodGet, "/v1/auth/oauth/providers", "", http.StatusOK, "/oauth/providers"},
		{"logout without token", http.MethodPost, "/v1/auth/logout", "", http.StatusOK, "/logout"},
		{"verification link without token", http.MethodGet, "/v1/auth/verify-email?token=abc", "", http.StatusOK, "/verify-email"},
		{"verification resend without token", http.MethodPost, "/v1/auth/verify-email/resend", "", http.StatusOK, "/verify-email/resend"},
		{"sessions without token", http.MethodGet, "/v1/auth/sessions", "", http.StatusUnauthorized, ""},
		{"encoded slash to sessions", http.MethodDelete, "/v1/auth/sessions%2Fs-1", "", http.StatusUnauthorized, ""},
		{"encoded slash after login", http.MethodGet, "/v1/auth/login%2F..%2Fsessions", "", http.StatusUnauthorized, ""},
		{"auth service health", http.MethodGet, "/v1/auth/health", "", http.StatusUnauthorized, ""},
		{"sessions with static token", http.MethodGet, "/v1/auth/sessions", static, http.StatusUnauthorized, ""},
		{"sessions with user JWT", http.MethodGet, "/v1/auth/sessions", userJWT, http.StatusOK, "/sessions"},
		{"one session with user JWT", http.MethodDelete, "/v1/auth/sessions/s-1", userJWT, http.StatusOK, "/sessions/s-1"},
		{"presets with user JWT", http.MethodGet, "/v1/presets/abc", userJWT, http.StatusOK, "/presets/abc"},
		{"presets with static token", http.MethodGet, "/v1/presets/abc", static, http.StatusUnauthorized, ""},
		{"race-data without token", http.MethodGet, "/v1/race-data/championships/f1/replays", "", http.StatusUnauthorized, ""},
		{"race-data with static token", http.MethodGet, "/v1/race-data/championships/f1/replays", static, http.StatusUnauthorized, ""},
		{"race-data with user JWT", http.MethodGet, "/v1/race-data/championships/f1/replays", userJWT, http.StatusOK, "/championships/f1/replays"},
		{"race-data with role-less JWT", http.MethodGet, "/v1/race-data/championships/f1/replays", legacyJWT, http.StatusOK, "/championships/f1/replays"},
		{"race-data with admin JWT", http.MethodGet, "/v1/race-data/championships/f1/replays", adminJWT, http.StatusOK, "/championships/f1/replays"},
		{"ingestion without token", http.MethodPost, "/v1/ingestion/providers/openf1/ingestions", "", http.StatusUnauthorized, ""},
		{"ingestion with user JWT", http.MethodPost, "/v1/ingestion/providers/openf1/ingestions", userJWT, http.StatusForbidden, ""},
		{"ingestion with shared-secret JWT", http.MethodPost, "/v1/ingestion/providers/openf1/ingestions", legacyJWT, http.StatusUnauthorized, ""},
		{"ingestion with admin JWT", http.MethodPost, "/v1/ingestion/providers/openf1/ingestions", adminJWT, http.StatusOK, "/providers/openf1/ingestions"},
		{"ingestion with static token", http.MethodPost, "/v1/ingestion/providers/openf1/ingestions", static, http.StatusOK, "/providers/openf1/ingestions"},
	}
	for _, tc := range cases {
		gotAuthorization, gotPath, gotQuery = "", "", ""
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.authorization != "" {
			req.Header.Set("Authorization", tc.authorization)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: status = %d body=%s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
		if gotPath != tc.wantUpstream {
			t.Fatalf("%s: upstream path = %q, want %q", tc.name, gotPath, tc.wantUpstream)
		}
		if _, query, _ := strings.Cut(tc.path, "?"); tc.wantUpstream != "" && gotQuery != query {
			t.Fatalf("%s: upstream query = %q, want %q", tc.name, gotQuery, query)
		}
		if tc.wantUpstream != "" && gotAuthorization != tc.authorization {
			t.Fatalf("%s: forwarded Authorization %q, want %q", tc.name, gotAuthorization, tc.authorization)
		}
	}
}

// TestNewHandler_UserTokenRejectionCodes proves each rejection on a user route carries its own
// code - in particular TOKEN_EXPIRED, which tells the client to refresh instead of logging in
// again - and that a user JWT on an admin route is FORBIDDEN, not a 401.
func TestNewHandler_UserTokenRejectionCodes(t *testing.T) {
	upstreamURL, _ := url.Parse("http://127.0.0.1:1")
	handler, err := newTestHandler(t, []domain.Route{
		{Prefix: "/v1/presets", UpstreamPrefix: "/presets", Targets: []*url.URL{upstreamURL}, Access: domain.AccessUser},
		{Prefix: "/v1/ingestion", Targets: []*url.URL{upstreamURL}, Access: domain.AccessAdmin},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		path, authorization, code string
		status                    int
	}{
		"no token":          {"/v1/presets", "", `"UNAUTHORIZED"`, http.StatusUnauthorized},
		"expired JWT":       {"/v1/presets", "Bearer " + signTestJWT(t, "user", -time.Minute), `"TOKEN_EXPIRED"`, http.StatusUnauthorized},
		"forged token":      {"/v1/presets", "Bearer not-a-jwt", `"INVALID_TOKEN"`, http.StatusUnauthorized},
		"expired admin JWT": {"/v1/ingestion", "Bearer " + signTestJWT(t, "admin", -time.Minute), `"TOKEN_EXPIRED"`, http.StatusUnauthorized},
		"user JWT on admin": {"/v1/ingestion", "Bearer " + signTestJWT(t, "user", time.Minute), `"FORBIDDEN"`, http.StatusForbidden},
		"no token on admin": {"/v1/ingestion", "", `"UNAUTHORIZED"`, http.StatusUnauthorized},
		"bad static token":  {"/v1/ingestion", "Bearer wrong-static-token", `"INVALID_TOKEN"`, http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.authorization != "" {
			req.Header.Set("Authorization", tc.authorization)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.code) {
			t.Fatalf("%s: status = %d body=%s, want %d %s", name, rec.Code, rec.Body.String(), tc.status, tc.code)
		}
	}
}

// TestNewHandler_RejectsInvalidRouteTables proves the router fails closed at build time on a
// route without an access policy and on a prefix declared twice, instead of serving it open or
// panicking inside ServeMux.
func TestNewHandler_RejectsInvalidRouteTables(t *testing.T) {
	upstreamURL, _ := url.Parse("http://127.0.0.1:1")
	targets := []*url.URL{upstreamURL}
	for name, routes := range map[string][]domain.Route{
		"no access policy": {{Prefix: "/v1/race-data", Targets: targets}},
		"duplicate prefix": {
			{Prefix: "/v1/race-data", Targets: targets, Access: domain.AccessUser},
			{Prefix: "/v1/race-data/", Targets: targets, Access: domain.AccessPublic},
		},
	} {
		if _, err := newTestHandler(t, routes); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}
