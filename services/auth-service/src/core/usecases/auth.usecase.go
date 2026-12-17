/**
##
## OverDrive 2026
## All Technical rights reserved
##
## auth.usecase.go - Package usecases source file for services/auth-service/src/core/usecases.
##
*/

package usecases

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"net/url"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"overdrive/shared/authjwt"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// accessTokenLifetime is how long an access token is valid; the client refreshes it after.
const accessTokenLifetime = 15 * time.Minute

type AuthQueryUseCase struct {
	repository ports.SessionRepository
	// signer issues the access tokens (Ed25519, AUTH_JWT_PRIVATE_KEY) and verifier checks them
	// with the matching public key.
	signer   *authjwt.Signer
	verifier *authjwt.Verifier
	// oauthStateKey signs the OAuth state. Derived from the private key, so it is the same on
	// every replica, but distinct from it: a state is never an access token, nor the reverse.
	oauthStateKey  []byte
	oauthProviders map[string]ports.OAuthProvider
	// oauthProviderOrder keeps ListOAuthProviders deterministic.
	oauthProviderOrder []string
	// now is the clock session expiry is checked against (time.Now; replaced in tests).
	now func() time.Time
	// comparePassword is bcrypt.CompareHashAndPassword; tests replace it to see which hash a
	// login compared against.
	comparePassword func(hash []byte, password []byte) error

	// Email verification of password registrations, set by WithEmailVerification.
	mailer          ports.Mailer
	verificationURL *url.URL
	// runAsync runs the email deliveries off the request (go f(); synchronous in tests).
	runAsync func(f func())
	// logf receives the failures of those background deliveries (log.Printf).
	logf func(format string, args ...any)
}

// NewAuthQueryUseCase builds and returns an auth use case with its required dependencies.
// oauthProviders are the enabled OAuth providers, addressed by their ID() in routes.
func NewAuthQueryUseCase(repository ports.SessionRepository, signer *authjwt.Signer, oauthProviders ...ports.OAuthProvider) *AuthQueryUseCase {
	verifier, err := authjwt.NewVerifierFromKeys(signer.PublicKey())
	if err != nil {
		panic("access token verifier: " + err.Error())
	}
	stateKey, err := signer.DeriveSecret(oauthStatePurpose)
	if err != nil {
		panic("oauth state key: " + err.Error())
	}
	u := &AuthQueryUseCase{
		repository:      repository,
		signer:          signer,
		verifier:        verifier,
		oauthStateKey:   stateKey,
		oauthProviders:  make(map[string]ports.OAuthProvider, len(oauthProviders)),
		now:             time.Now,
		comparePassword: bcrypt.CompareHashAndPassword,
		runAsync:        func(f func()) { go f() },
		logf:            log.Printf,
	}
	// Computed now rather than on first use: otherwise the first unknown-email login after a
	// start would also pay for generating it, and take twice as long as a wrong password.
	dummyPasswordHash()
	for _, provider := range oauthProviders {
		if _, exists := u.oauthProviders[provider.ID()]; exists {
			panic("duplicate oauth provider id: " + provider.ID())
		}
		u.oauthProviders[provider.ID()] = provider
		u.oauthProviderOrder = append(u.oauthProviderOrder, provider.ID())
	}
	return u
}

// Login signs in with an email and password. Every refusal of the credentials is
// ErrInvalidCredentials and costs one bcrypt comparison: an unknown email, or an OAuth-only
// account (no password), is compared against dummyPasswordHash, so the response time does not
// tell whether the address has an account (an empty hash would fail at once, a missing user
// would skip bcrypt). Right credentials on an unconfirmed account are ErrEmailNotVerified.
func (u *AuthQueryUseCase) Login(ctx context.Context, email string, password string) (*domain.LoginResponse, error) {
	user, err := u.repository.GetUserByEmail(ctx, domain.NormalizeEmail(email))
	if err != nil {
		return nil, err
	}

	// An OAuth-only account has no password: it is refused here, on purpose, not by bcrypt
	// failing on an empty hash. The dummy comparison keeps its timing that of a wrong password.
	if user == nil || user.UsesOAuth || user.PasswordHash == "" {
		_ = u.comparePassword(dummyPasswordHash(), []byte(password))
		return nil, domain.ErrInvalidCredentials
	}
	if err := u.comparePassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return nil, domain.ErrInvalidCredentials
	}
	// Checked after the password only: telling an unconfirmed account apart is then no leak.
	if !user.EmailVerified {
		return nil, domain.ErrEmailNotVerified
	}
	return u.startSession(ctx, user)
}

// dummyPasswordHash is the bcrypt hash Login compares against when there is no real one. It is
// made with the cost of real password hashes (hashPassword), so the comparison takes as long,
// and computed once per process, when the first use case is built (NewAuthQueryUseCase). Its password is random and discarded: nothing
// can match it.
var dummyPasswordHash = sync.OnceValue(func() []byte {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic("dummy password hash: " + err.Error())
	}
	hash, err := bcrypt.GenerateFromPassword(secret, passwordHashCost)
	if err != nil {
		panic("dummy password hash: " + err.Error())
	}
	return hash
})

// Register creates a password account and emails it a verification link: the account cannot
// log in before the link is followed (see VerifyEmail), so no session is opened here. The email
// is normalised (trimmed, lower-cased) and validated, the password must be 8 to 72 bytes and the
// username 1 to 50 characters once trimmed: any other input is a *domain.ValidationError.
//
// An address already registered, in any letter case, is ErrEmailAlreadyRegistered, also when a
// concurrent registration of the same address wins the insert. One exception: a password account
// never verified and whose link has expired is deleted and the address registered anew, so that
// nobody can hold an address they do not own by registering it and never confirming it. An
// account whose link is still valid is kept: replacing it would let anyone swap in their own
// password just before the owner confirms.
func (u *AuthQueryUseCase) Register(ctx context.Context, email string, password string, username string) (*domain.RegistrationResponse, error) {
	email, err := domain.ValidateEmail(email)
	if err != nil {
		return nil, err
	}
	if err := domain.ValidatePassword(password); err != nil {
		return nil, err
	}
	username, err = domain.ValidateUsername(username)
	if err != nil {
		return nil, err
	}

	// The lookup spares a bcrypt hash for a taken address; the unique constraint behind AddUser
	// is what settles a race between two registrations of the same address.
	existingUser, err := u.repository.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if existingUser != nil {
		if err := u.releaseAbandonedRegistration(ctx, existingUser); err != nil {
			return nil, err
		}
	}

	passwordHash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	user, err := u.repository.AddUser(ctx, email, passwordHash, username)
	if err != nil {
		return nil, err
	}
	u.sendVerificationAsync(ctx, user)
	return &domain.RegistrationResponse{EmailVerificationRequired: true}, nil
}

// Refresh exchanges a valid refresh token for a new access token and rotates the refresh token.
// The session keeps its expiresAt (absolute lifetime): an expired session is deleted and answers
// ErrSessionExpired, and a refresh token already rotated out revokes the whole session
// (ErrRefreshTokenReused), see authenticateSession.
func (u *AuthQueryUseCase) Refresh(ctx context.Context, refreshToken string, sessionID string) (*domain.RefreshResponse, error) {
	if _, err := u.authenticateSession(ctx, refreshToken, sessionID); err != nil {
		return nil, err
	}

	session, err := u.repository.RefreshToken(ctx, sessionID, refreshToken)
	if errors.Is(err, domain.ErrRefreshTokenReused) {
		// Another request rotated this very token first: the same token was used twice.
		return nil, u.revokeSession(ctx, sessionID, domain.ErrRefreshTokenReused)
	}
	if err != nil {
		return nil, err
	}

	user, err := u.repository.GetUserByID(ctx, session.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, domain.ErrInvalidSession
	}

	token, err := u.generateJWT(user)
	if err != nil {
		return nil, err
	}

	return &domain.RefreshResponse{
		Token:        token,
		RefreshToken: session.RefreshToken,
		ExpiresAt:    session.ExpiresAt,
	}, nil
}

// Logout revokes the session the caller holds the current refresh token of. A session that is
// unknown or already expired is already unusable, so logging out of it succeeds; a wrong token
// is ErrInvalidToken and leaves the session alone; a rotated-out token revokes the session and
// answers ErrRefreshTokenReused, as Refresh does.
func (u *AuthQueryUseCase) Logout(ctx context.Context, refreshToken string, sessionID string) error {
	_, err := u.authenticateSession(ctx, refreshToken, sessionID)
	switch {
	case errors.Is(err, domain.ErrInvalidSession), errors.Is(err, domain.ErrSessionExpired):
		return nil
	case err != nil:
		return err
	}
	return u.repository.DeleteSession(ctx, sessionID)
}

// authenticateSession returns the session when refreshToken is its current refresh token. An
// expired session is deleted (ErrSessionExpired). A token that does not match is checked against
// the session's rotated-out tokens: a match means a stolen or replayed token, and the session is
// revoked (ErrRefreshTokenReused); anything else is ErrInvalidToken.
func (u *AuthQueryUseCase) authenticateSession(ctx context.Context, refreshToken string, sessionID string) (*domain.AuthSession, error) {
	session, err := u.repository.GetSessionByID(ctx, sessionID)
	if err != nil || session == nil {
		return nil, domain.ErrInvalidSession
	}

	if session.IsExpired(u.now()) {
		return nil, u.revokeSession(ctx, sessionID, domain.ErrSessionExpired)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(session.RefreshToken), []byte(refreshToken)); err != nil {
		rotated, err := u.repository.IsRotatedRefreshToken(ctx, sessionID, refreshToken)
		if err != nil {
			return nil, err
		}
		if rotated {
			return nil, u.revokeSession(ctx, sessionID, domain.ErrRefreshTokenReused)
		}
		return nil, domain.ErrInvalidToken
	}
	return session, nil
}

// revokeSession deletes the session and returns reason. If the deletion fails, the error
// still matches reason (errors.Is) so the client gets the same answer; the failure is joined for
// the logs, and the next attempt retries the deletion.
func (u *AuthQueryUseCase) revokeSession(ctx context.Context, sessionID string, reason error) error {
	if err := u.repository.DeleteSession(ctx, sessionID); err != nil {
		return errors.Join(reason, err)
	}
	return reason
}

// startSession issues an access token and persists a new refresh session for user.
func (u *AuthQueryUseCase) startSession(ctx context.Context, user *domain.User) (*domain.LoginResponse, error) {
	token, err := u.generateJWT(user)
	if err != nil {
		return nil, err
	}
	session, err := u.repository.AddUserSession(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &domain.LoginResponse{
		Token:        token,
		SessionID:    session.ID,
		RefreshToken: session.RefreshToken,
		ExpiresAt:    session.ExpiresAt,
	}, nil
}

// passwordHashCost is the bcrypt cost of password hashes, real and dummy alike.
const passwordHashCost = bcrypt.DefaultCost

func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordHashCost)
	if err != nil {
		return "", err
	}

	return string(hash), nil
}

// generateJWT issues the access token of user. The `role` claim is read again from the database
// at every login and refresh, so a promotion or demotion applies at the next refresh at the
// latest (access tokens live 15 minutes). An unknown or empty role is issued as RoleUser.
func (u *AuthQueryUseCase) generateJWT(user *domain.User) (string, error) {
	role := domain.RoleUser
	if user.Role == domain.RoleAdmin {
		role = domain.RoleAdmin
	}
	// No personal data: a JWT is only signed, not encrypted, and travels in headers, logs and
	// browser storage. Clients needing the email or name ask for them; services key on `sub`.
	// The signer adds iss, aud and the at+jwt type that every consumer checks.
	return u.signer.Sign(authjwt.Claims{UserID: user.ID, Role: string(role)}, time.Now(), accessTokenLifetime)
}

// VerifyToken parses and validates a bearer JWT issued by generateJWT, returning the
// authenticated user ID (the "sub" claim). Used by the HTTP layer to enforce that a caller
// can only act on their own sessions (see the requireUser middleware).
// Verification is delegated to shared/authjwt, the single implementation also used by the
// gateway and user-data-service; every failure (expiry included) maps to ErrInvalidToken.
func (u *AuthQueryUseCase) VerifyToken(tokenString string) (string, error) {
	userID, err := u.verifier.Verify(tokenString)
	if err != nil {
		return "", domain.ErrInvalidToken
	}
	return userID, nil
}
