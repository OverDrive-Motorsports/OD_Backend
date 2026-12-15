/**
##
## OverDrive 2026
## All Technical rights reserved
##
## oauth.usecase.go - Provider-agnostic OAuth sign-in / sign-up flow of AuthQueryUseCase.
##
*/

package usecases

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// oauthStateType is the `typ` header of an OAuth state, so it can't pass for another token.
	oauthStateType = "oauth-state+jwt"
	// oauthStatePurpose names the key derived from the access-token key to sign the states.
	oauthStatePurpose  = "oauth-state"
	oauthStateLifetime = 10 * time.Minute
	maxDisplayNameLen  = 50 // User.displayName is VarChar(50)
)

// ListOAuthProviders returns the enabled providers, in registration order.
func (u *AuthQueryUseCase) ListOAuthProviders() []domain.OAuthProviderInfo {
	infos := make([]domain.OAuthProviderInfo, 0, len(u.oauthProviderOrder))
	for _, id := range u.oauthProviderOrder {
		infos = append(infos, domain.OAuthProviderInfo{ID: id, Name: u.oauthProviders[id].Name()})
	}
	return infos
}

// OAuthAuthorize starts a flow: it returns the provider consent URL, a signed state bound to
// this provider and to this flow's PKCE verifier, and that verifier, which the client must send
// back with the code. The state is accepted once (see resolveOAuthIdentity).
func (u *AuthQueryUseCase) OAuthAuthorize(providerID string) (*domain.OAuthAuthorization, error) {
	provider, err := u.oauthProvider(providerID)
	if err != nil {
		return nil, err
	}

	verifier, err := randomURLSafe(32)
	if err != nil {
		return nil, err
	}
	challenge := pkceChallenge(verifier)
	state, err := u.generateOAuthState(provider.ID(), challenge)
	if err != nil {
		return nil, err
	}

	return &domain.OAuthAuthorization{
		URL:          provider.AuthCodeURL(state, challenge),
		State:        state,
		CodeVerifier: verifier,
	}, nil
}

// OAuthLogin signs in the user already linked to the provider identity behind callback.Code.
func (u *AuthQueryUseCase) OAuthLogin(ctx context.Context, providerID string, callback domain.OAuthCallback) (*domain.LoginResponse, error) {
	identity, err := u.resolveOAuthIdentity(ctx, providerID, callback)
	if err != nil {
		return nil, err
	}

	user, err := u.repository.GetUserByOAuthAccount(ctx, identity.Provider, identity.Subject)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, domain.ErrOAuthAccountNotLinked
	}
	return u.startSession(ctx, user)
}

// OAuthRegister creates a password-less user linked to the provider identity, then signs it in.
// username is optional; the provider's display name (or the email local part) is used otherwise.
func (u *AuthQueryUseCase) OAuthRegister(ctx context.Context, providerID string, callback domain.OAuthCallback, username string) (*domain.LoginResponse, error) {
	identity, err := u.resolveOAuthIdentity(ctx, providerID, callback)
	if err != nil {
		return nil, err
	}

	if linked, err := u.repository.GetUserByOAuthAccount(ctx, identity.Provider, identity.Subject); err != nil {
		return nil, err
	} else if linked != nil {
		return nil, domain.ErrOAuthAccountAlreadyLinked
	}

	// Linking a provider to an existing (e.g. password) account must be an explicit,
	// authenticated action; doing it silently here would let the provider take over the account.
	if existing, err := u.repository.GetUserByEmail(ctx, identity.Email); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, domain.ErrEmailAlreadyRegistered
	}

	user, err := u.repository.AddOAuthUser(ctx, identity.Email, oauthDisplayName(username, identity), identity.Provider, identity.Subject)
	if err != nil {
		return nil, err
	}
	return u.startSession(ctx, user)
}

// resolveOAuthIdentity validates the callback and exchanges its code with the provider. The
// state must be one this service issued for this provider, still valid, issued with the PKCE
// verifier sent alongside it (so a state can't be paired with another flow's code and verifier),
// and never used before: it is consumed before the code is exchanged, so even a failed exchange
// burns it and the client starts a new flow.
func (u *AuthQueryUseCase) resolveOAuthIdentity(ctx context.Context, providerID string, callback domain.OAuthCallback) (*domain.OAuthIdentity, error) {
	provider, err := u.oauthProvider(providerID)
	if err != nil {
		return nil, err
	}
	state, err := u.verifyOAuthState(callback.State, provider.ID())
	if err != nil {
		return nil, err
	}
	if callback.Code == "" || callback.CodeVerifier == "" {
		return nil, domain.ErrOAuthExchangeFailed
	}
	if subtle.ConstantTimeCompare([]byte(pkceChallenge(callback.CodeVerifier)), []byte(state.challenge)) != 1 {
		return nil, domain.ErrInvalidOAuthState
	}
	if err := u.repository.ConsumeOAuthState(ctx, state.id, state.expiresAt); err != nil {
		return nil, err
	}

	identity, err := provider.ExchangeCode(ctx, callback.Code, callback.CodeVerifier)
	if err != nil {
		return nil, err
	}
	if identity.Email == "" || !identity.EmailVerified {
		return nil, domain.ErrOAuthEmailNotVerified
	}
	identity.Provider = provider.Type()
	identity.Email = strings.ToLower(strings.TrimSpace(identity.Email))
	return identity, nil
}

func (u *AuthQueryUseCase) oauthProvider(providerID string) (ports.OAuthProvider, error) {
	provider, ok := u.oauthProviders[providerID]
	if !ok {
		return nil, domain.ErrUnknownOAuthProvider
	}
	return provider, nil
}

// generateOAuthState returns a short-lived JWT naming the flow (`jti`, recorded when the state
// is used), its provider and its PKCE challenge. It is signed with HS256 and oauthStateKey, a key
// of its own: never the access-token key, whose tokens are EdDSA, so neither kind of token can
// be presented as the other.
func (u *AuthQueryUseCase) generateOAuthState(providerID string, challenge string) (string, error) {
	id, err := randomURLSafe(16)
	if err != nil {
		return "", err
	}
	now := u.now()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"jti":  id,
		"prv":  providerID,
		"pkce": challenge,
		"iat":  now.Unix(),
		"exp":  now.Add(oauthStateLifetime).Unix(),
	})
	token.Header["typ"] = oauthStateType
	return token.SignedString(u.oauthStateKey)
}

// oauthState is what a verified state says about its flow.
type oauthState struct {
	id        string
	challenge string
	expiresAt time.Time
}

// verifyOAuthState checks a state's signature, type, expiry and provider, and returns its flow.
// Whether it was already used is checked afterwards, by consuming it.
func (u *AuthQueryUseCase) verifyOAuthState(state string, providerID string) (oauthState, error) {
	if state == "" {
		return oauthState{}, domain.ErrInvalidOAuthState
	}
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(state, claims, func(token *jwt.Token) (any, error) {
		if token.Header["typ"] != oauthStateType {
			return nil, domain.ErrInvalidOAuthState
		}
		return u.oauthStateKey, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(u.now))
	if err != nil {
		return oauthState{}, domain.ErrInvalidOAuthState
	}
	id, _ := claims["jti"].(string)
	challenge, _ := claims["pkce"].(string)
	expiresAt, _ := claims.GetExpirationTime()
	if claims["prv"] != providerID || id == "" || challenge == "" || expiresAt == nil {
		return oauthState{}, domain.ErrInvalidOAuthState
	}
	return oauthState{id: id, challenge: challenge, expiresAt: expiresAt.Time}, nil
}

func oauthDisplayName(requested string, identity *domain.OAuthIdentity) string {
	name := strings.TrimSpace(requested)
	if name == "" {
		name = strings.TrimSpace(identity.DisplayName)
	}
	if name == "" {
		name, _, _ = strings.Cut(identity.Email, "@")
	}
	for utf8.RuneCountInString(name) > maxDisplayNameLen {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLSafe(size int) (string, error) {
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
