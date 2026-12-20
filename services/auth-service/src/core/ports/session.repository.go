/**
##
## OverDrive 2026
## All Technical rights reserved
##
## session.service.go - Package ports source file for services/auth-service/src/core/ports.
##
*/

package ports

import (
	"context"
	"overdrive/services/auth-service/src/core/domain"
	"time"
)

type SessionRepository interface {
	GetUserSessions(ctx context.Context, userID string) ([]domain.AuthSession, error)
	GetUserSession(ctx context.Context, userID string, sessionID string) (*domain.AuthSession, error)
	GetSessionByID(ctx context.Context, sessionID string) (*domain.AuthSession, error)
	AddUserSession(ctx context.Context, userID string) (*domain.AuthSession, error)
	// RemoveUserSession returns domain.ErrSessionNotFound when userID owns no such session.
	RemoveUserSession(ctx context.Context, userID string, sessionID string) error
	// GetUserByEmail matches email case-insensitively, so accounts stored before emails were
	// lower-cased are found too.
	GetUserByEmail(ctx context.Context, email string) (*domain.User, error)
	GetUserByID(ctx context.Context, userID string) (*domain.User, error)
	// AddUser stores a password account, its email not verified yet. It returns
	// domain.ErrEmailAlreadyRegistered when the email is already taken.
	AddUser(ctx context.Context, email string, passwordHash string, username string) (*domain.User, error)
	// DeleteUnverifiedUser deletes userID only if its email is still unverified, and reports
	// whether it did.
	DeleteUnverifiedUser(ctx context.Context, userID string) (bool, error)

	// CreateEmailVerification replaces userID's pending verification with a new one expiring at
	// expiresAt, and returns its token (only its digest is stored).
	CreateEmailVerification(ctx context.Context, userID string, expiresAt time.Time) (string, error)
	// GetEmailVerification returns the pending verification of token, or nil if there is none
	// (expired ones included: the caller checks ExpiresAt).
	GetEmailVerification(ctx context.Context, token string) (*domain.EmailVerification, error)
	// HasLiveEmailVerification reports whether userID has a verification not expired at now.
	HasLiveEmailVerification(ctx context.Context, userID string, now time.Time) (bool, error)
	// MarkEmailVerified confirms userID's email and deletes its pending verifications, at once.
	MarkEmailVerified(ctx context.Context, userID string) error
	GetUserByOAuthAccount(ctx context.Context, provider domain.OAuthProviderType, subject string) (*domain.User, error)
	// AddOAuthUser creates a password-less user linked to the provider identity, in one
	// transaction. When a concurrent registration got there first it returns
	// ErrOAuthAccountAlreadyLinked (same identity) or ErrEmailAlreadyRegistered (same email).
	AddOAuthUser(ctx context.Context, email string, username string, provider domain.OAuthProviderType, subject string) (*domain.User, error)
	// ConsumeOAuthState records that the OAuth state stateID (valid until expiresAt) has been
	// used, and returns ErrInvalidOAuthState if it already was, even by a concurrent request.
	ConsumeOAuthState(ctx context.Context, stateID string, expiresAt time.Time) error
	// RefreshToken rotates the session's refresh token: usedRefreshToken (the one just verified)
	// is recorded as rotated and a new token replaces it, the session's expiresAt unchanged.
	// It returns domain.ErrRefreshTokenReused when usedRefreshToken was already rotated, which
	// is how the loser of two concurrent refreshes with the same token is detected.
	RefreshToken(ctx context.Context, sessionID string, usedRefreshToken string) (*domain.AuthSession, error)
	// IsRotatedRefreshToken reports whether refreshToken is a token of sessionID retired by an
	// earlier rotation.
	IsRotatedRefreshToken(ctx context.Context, sessionID string, refreshToken string) (bool, error)
	// DeleteSession deletes the session whoever owns it, with its rotated tokens. Deleting a
	// session that no longer exists is not an error.
	DeleteSession(ctx context.Context, sessionID string) error
}
