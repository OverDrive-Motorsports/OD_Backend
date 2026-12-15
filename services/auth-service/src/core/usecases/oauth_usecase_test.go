/**
##
## OverDrive 2026
## All Technical rights reserved
##
## oauth_usecase_test.go - Tests for the OAuth flow of AuthQueryUseCase.
##
*/

package usecases

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/core/domain"

	"github.com/golang-jwt/jwt/v5"
)

// fakeOAuthProvider is a ports.OAuthProvider returning a canned identity.
type fakeOAuthProvider struct {
	id       string
	identity *domain.OAuthIdentity
	err      error

	gotCode     string
	gotVerifier string
}

func (p *fakeOAuthProvider) ID() string                     { return p.id }
func (p *fakeOAuthProvider) Name() string                   { return strings.ToUpper(p.id) }
func (p *fakeOAuthProvider) Type() domain.OAuthProviderType { return domain.OAuthProviderGoogle }

func (p *fakeOAuthProvider) AuthCodeURL(state string, codeChallenge string) string {
	return "https://provider.test/auth?" + url.Values{"state": {state}, "code_challenge": {codeChallenge}}.Encode()
}

func (p *fakeOAuthProvider) ExchangeCode(ctx context.Context, code string, codeVerifier string) (*domain.OAuthIdentity, error) {
	p.gotCode, p.gotVerifier = code, codeVerifier
	if p.err != nil {
		return nil, p.err
	}
	identity := *p.identity
	return &identity, nil
}

func newGoogleFake() *fakeOAuthProvider {
	return &fakeOAuthProvider{id: "google", identity: &domain.OAuthIdentity{
		Subject: "google-sub-1", Email: "User@Example.com", EmailVerified: true, DisplayName: "Jane Doe",
	}}
}

// authorize runs OAuthAuthorize and returns a callback the client would send back.
func authorize(t *testing.T, uc *AuthQueryUseCase, providerID string) domain.OAuthCallback {
	t.Helper()
	auth, err := uc.OAuthAuthorize(providerID)
	if err != nil {
		t.Fatalf("OAuthAuthorize failed: %v", err)
	}
	return domain.OAuthCallback{Code: "auth-code", State: auth.State, CodeVerifier: auth.CodeVerifier}
}

func TestListOAuthProviders_KeepsRegistrationOrder(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, &fakeOAuthProvider{id: "google"}, &fakeOAuthProvider{id: "f1tv"})

	got := uc.ListOAuthProviders()
	if len(got) != 2 || got[0].ID != "google" || got[1].ID != "f1tv" || got[0].Name != "GOOGLE" {
		t.Fatalf("unexpected providers: %+v", got)
	}
}

func TestOAuthAuthorize_UnknownProvider(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, newGoogleFake())

	if _, err := uc.OAuthAuthorize("github"); !errors.Is(err, domain.ErrUnknownOAuthProvider) {
		t.Fatalf("expected ErrUnknownOAuthProvider, got %v", err)
	}
}

// TestOAuthAuthorize_URLCarriesStateAndS256Challenge proves the consent URL embeds the returned
// state and the S256 challenge of the returned verifier (never the verifier itself).
func TestOAuthAuthorize_URLCarriesStateAndS256Challenge(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, newGoogleFake())

	auth, err := uc.OAuthAuthorize("google")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	parsed, _ := url.Parse(auth.URL)
	query := parsed.Query()
	if query.Get("state") != auth.State {
		t.Fatalf("state mismatch in URL")
	}
	if query.Get("code_challenge") != pkceChallenge(auth.CodeVerifier) || strings.Contains(auth.URL, auth.CodeVerifier) {
		t.Fatalf("URL must carry the S256 challenge, not the verifier: %s", auth.URL)
	}
}

func TestOAuthLogin_Success(t *testing.T) {
	provider := newGoogleFake()
	repo := &fakeSessionRepository{usersByOAuth: map[string]*domain.User{
		"GOOGLE:google-sub-1": {ID: "user-1", Email: "user@example.com"},
	}}
	uc := NewAuthQueryUseCase(repo, testSigner, provider)
	callback := authorize(t, uc, "google")

	resp, err := uc.OAuthLogin(context.Background(), "google", callback)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Token == "" || resp.SessionID != "session-1" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if provider.gotCode != "auth-code" || provider.gotVerifier != callback.CodeVerifier {
		t.Fatalf("provider did not receive code/verifier: %q %q", provider.gotCode, provider.gotVerifier)
	}
	if userID, err := uc.VerifyToken(resp.Token); err != nil || userID != "user-1" {
		t.Fatalf("issued token does not authenticate user-1: %q %v", userID, err)
	}
}

func TestOAuthLogin_NotLinked(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, newGoogleFake())

	_, err := uc.OAuthLogin(context.Background(), "google", authorize(t, uc, "google"))
	if !errors.Is(err, domain.ErrOAuthAccountNotLinked) {
		t.Fatalf("expected ErrOAuthAccountNotLinked, got %v", err)
	}
}

// TestOAuthLogin_RejectsInvalidStates proves a state is refused, before the provider is called
// and without being recorded as used, when it is empty or garbage, was issued for another
// provider, by another deployment (another key), has expired, or is not a state at all (an access
// token). Each callback carries the verifier its state was issued with where there is one, so
// only the state itself is at fault.
func TestOAuthLogin_RejectsInvalidStates(t *testing.T) {
	google, other := newGoogleFake(), &fakeOAuthProvider{id: "other", identity: newGoogleFake().identity}
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testSigner, google, other)
	foreignKey := NewAuthQueryUseCase(&fakeSessionRepository{}, newTestSigner(), google)
	expired := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, google)
	expired.now = func() time.Time { return time.Now().Add(-oauthStateLifetime - time.Second) }
	accessToken, _ := uc.generateJWT(&domain.User{ID: "user-1", Email: "user@example.com"})

	cases := map[string]domain.OAuthCallback{
		"empty":                {State: ""},
		"garbage":              {State: "not-a-jwt"},
		"other provider state": authorize(t, uc, "other"),
		"another key":          authorize(t, foreignKey, "google"),
		"expired":              authorize(t, expired, "google"),
		"access token":         {State: accessToken},
	}
	for name, callback := range cases {
		t.Run(name, func(t *testing.T) {
			callback.Code = "auth-code"
			if callback.CodeVerifier == "" {
				callback.CodeVerifier = "v"
			}
			if _, err := uc.OAuthLogin(context.Background(), "google", callback); !errors.Is(err, domain.ErrInvalidOAuthState) {
				t.Fatalf("expected ErrInvalidOAuthState, got %v", err)
			}
		})
	}
	if google.gotCode != "" || len(repo.usedOAuthStates) != 0 {
		t.Fatalf("an invalid state must not reach the provider nor be recorded (recorded %d)", len(repo.usedOAuthStates))
	}
}

// TestOAuthState_CannotBeUsedTwice proves a state is accepted once: replaying a callback,
// successful or not, or reusing the state for the other callback, is refused before the provider
// is called again. A failed exchange still uses the state up.
func TestOAuthState_CannotBeUsedTwice(t *testing.T) {
	provider := newGoogleFake()
	repo := &fakeSessionRepository{usersByOAuth: map[string]*domain.User{"GOOGLE:google-sub-1": {ID: "user-1"}}}
	uc := NewAuthQueryUseCase(repo, testSigner, provider)
	callback := authorize(t, uc, "google")

	if _, err := uc.OAuthLogin(context.Background(), "google", callback); err != nil {
		t.Fatalf("first use: %v", err)
	}
	provider.gotCode = ""
	if _, err := uc.OAuthLogin(context.Background(), "google", callback); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("replayed login: expected ErrInvalidOAuthState, got %v", err)
	}
	if _, err := uc.OAuthRegister(context.Background(), "google", callback, ""); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("state reused to register: expected ErrInvalidOAuthState, got %v", err)
	}
	if provider.gotCode != "" {
		t.Fatal("a used state must not reach the provider")
	}

	provider.err = domain.ErrOAuthExchangeFailed
	failed := authorize(t, uc, "google")
	if _, err := uc.OAuthLogin(context.Background(), "google", failed); !errors.Is(err, domain.ErrOAuthExchangeFailed) {
		t.Fatalf("failed exchange: expected ErrOAuthExchangeFailed, got %v", err)
	}
	provider.err = nil
	if _, err := uc.OAuthLogin(context.Background(), "google", failed); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("retry after a failed exchange: expected ErrInvalidOAuthState, got %v", err)
	}
}

// TestOAuthState_BoundToItsVerifier proves a state is refused when presented with another
// flow's PKCE verifier (an attacker pairing a victim's state with their own code and verifier,
// or the reverse), before the provider is called, and that the refusal does not use the state
// up: its own flow still completes.
func TestOAuthState_BoundToItsVerifier(t *testing.T) {
	provider := newGoogleFake()
	repo := &fakeSessionRepository{usersByOAuth: map[string]*domain.User{"GOOGLE:google-sub-1": {ID: "user-1"}}}
	uc := NewAuthQueryUseCase(repo, testSigner, provider)
	mine, theirs := authorize(t, uc, "google"), authorize(t, uc, "google")

	crossed := domain.OAuthCallback{Code: "auth-code", State: mine.State, CodeVerifier: theirs.CodeVerifier}
	if _, err := uc.OAuthLogin(context.Background(), "google", crossed); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("state with another flow's verifier: expected ErrInvalidOAuthState, got %v", err)
	}
	if _, err := uc.OAuthRegister(context.Background(), "google", crossed, ""); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("register with another flow's verifier: expected ErrInvalidOAuthState, got %v", err)
	}
	if provider.gotCode != "" || len(repo.usedOAuthStates) != 0 {
		t.Fatal("a crossed state must not reach the provider nor be recorded")
	}
	if _, err := uc.OAuthLogin(context.Background(), "google", mine); err != nil {
		t.Fatalf("the state's own flow: %v", err)
	}
}

// TestOAuthState_ConsumeFailure proves a database failure while recording the state is returned
// as such (a 500), not as an invalid state, and the provider is not called.
func TestOAuthState_ConsumeFailure(t *testing.T) {
	provider := newGoogleFake()
	failure := errors.New("database down")
	uc := NewAuthQueryUseCase(&fakeSessionRepository{consumeOAuthStateErr: failure}, testSigner, provider)

	if _, err := uc.OAuthLogin(context.Background(), "google", authorize(t, uc, "google")); !errors.Is(err, failure) {
		t.Fatalf("expected the database error, got %v", err)
	}
	if provider.gotCode != "" {
		t.Fatal("the provider must not be called when the state could not be recorded")
	}
}

// TestOAuthState_AndAccessTokenAreNotInterchangeable proves the two kinds of token are signed
// differently (a state with HS256 and a key derived for it, an access token with EdDSA and the
// private key) and that each is refused where the other is expected: a state never
// authenticates an API call, an access token never completes an OAuth flow.
func TestOAuthState_AndAccessTokenAreNotInterchangeable(t *testing.T) {
	provider := newGoogleFake()
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, provider)
	state := authorize(t, uc, "google")
	accessToken, err := uc.generateJWT(&domain.User{ID: "user-1"})
	if err != nil {
		t.Fatal(err)
	}

	algorithm := func(token string) string {
		parsed, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
		if err != nil {
			t.Fatal(err)
		}
		return parsed.Method.Alg()
	}
	if algorithm(state.State) != "HS256" || algorithm(accessToken) != "EdDSA" {
		t.Fatalf("state signed with %s, access token with %s", algorithm(state.State), algorithm(accessToken))
	}

	if _, err := uc.VerifyToken(state.State); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("state as access token: expected ErrInvalidToken, got %v", err)
	}
	state.State = accessToken
	if _, err := uc.OAuthLogin(context.Background(), "google", state); !errors.Is(err, domain.ErrInvalidOAuthState) {
		t.Fatalf("access token as state: expected ErrInvalidOAuthState, got %v", err)
	}
	if provider.gotCode != "" {
		t.Fatal("an access token must not reach the provider")
	}
}

func TestOAuthLogin_MissingCodeOrVerifier(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, newGoogleFake())
	callback := authorize(t, uc, "google")
	callback.CodeVerifier = ""

	if _, err := uc.OAuthLogin(context.Background(), "google", callback); !errors.Is(err, domain.ErrOAuthExchangeFailed) {
		t.Fatalf("expected ErrOAuthExchangeFailed, got %v", err)
	}
}

func TestOAuthLogin_ProviderError(t *testing.T) {
	provider := newGoogleFake()
	provider.err = domain.ErrOAuthExchangeFailed
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, provider)

	if _, err := uc.OAuthLogin(context.Background(), "google", authorize(t, uc, "google")); !errors.Is(err, domain.ErrOAuthExchangeFailed) {
		t.Fatalf("expected ErrOAuthExchangeFailed, got %v", err)
	}
}

func TestOAuthLogin_UnverifiedEmail(t *testing.T) {
	provider := newGoogleFake()
	provider.identity.EmailVerified = false
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, provider)

	if _, err := uc.OAuthLogin(context.Background(), "google", authorize(t, uc, "google")); !errors.Is(err, domain.ErrOAuthEmailNotVerified) {
		t.Fatalf("expected ErrOAuthEmailNotVerified, got %v", err)
	}
}

func TestOAuthRegister_Success(t *testing.T) {
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testSigner, newGoogleFake())

	resp, err := uc.OAuthRegister(context.Background(), "google", authorize(t, uc, "google"), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.SessionID != "session-1" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if repo.addedOAuthLink != "GOOGLE:google-sub-1" {
		t.Fatalf("unexpected link: %q", repo.addedOAuthLink)
	}
	if repo.addedOAuthUser.Email != "user@example.com" || repo.addedOAuthUser.DisplayName != "Jane Doe" {
		t.Fatalf("expected normalized email and provider display name, got %+v", repo.addedOAuthUser)
	}
}

func TestOAuthRegister_UsesRequestedUsername(t *testing.T) {
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testSigner, newGoogleFake())

	if _, err := uc.OAuthRegister(context.Background(), "google", authorize(t, uc, "google"), "  speedy  "); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.addedOAuthUser.DisplayName != "speedy" {
		t.Fatalf("expected requested username, got %q", repo.addedOAuthUser.DisplayName)
	}
}

func TestOAuthRegister_AlreadyLinked(t *testing.T) {
	repo := &fakeSessionRepository{usersByOAuth: map[string]*domain.User{"GOOGLE:google-sub-1": {ID: "user-1"}}}
	uc := NewAuthQueryUseCase(repo, testSigner, newGoogleFake())

	_, err := uc.OAuthRegister(context.Background(), "google", authorize(t, uc, "google"), "")
	if !errors.Is(err, domain.ErrOAuthAccountAlreadyLinked) || repo.addedOAuthUser != nil {
		t.Fatalf("expected ErrOAuthAccountAlreadyLinked without creating a user, got %v", err)
	}
}

// TestOAuthRegister_EmailTakenIsNotSilentlyLinked proves an existing account with the same
// email is never taken over by an OAuth sign-up.
func TestOAuthRegister_EmailTakenIsNotSilentlyLinked(t *testing.T) {
	repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{"user@example.com": {ID: "user-1"}}}
	uc := NewAuthQueryUseCase(repo, testSigner, newGoogleFake())

	_, err := uc.OAuthRegister(context.Background(), "google", authorize(t, uc, "google"), "")
	if !errors.Is(err, domain.ErrEmailAlreadyRegistered) || repo.addedOAuthUser != nil {
		t.Fatalf("expected ErrEmailAlreadyRegistered without creating a user, got %v", err)
	}
}

func TestOAuthDisplayName_FallbacksAndTruncation(t *testing.T) {
	if got := oauthDisplayName("", &domain.OAuthIdentity{Email: "max@example.com"}); got != "max" {
		t.Fatalf("expected email local part, got %q", got)
	}
	long := strings.Repeat("é", 60)
	if got := oauthDisplayName(long, &domain.OAuthIdentity{}); len([]rune(got)) != maxDisplayNameLen {
		t.Fatalf("expected %d runes, got %d", maxDisplayNameLen, len([]rune(got)))
	}
}

func TestNewAuthQueryUseCase_DuplicateProviderPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatalf("expected panic on duplicate provider id")
		}
	}()
	NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner, newGoogleFake(), newGoogleFake())
}
