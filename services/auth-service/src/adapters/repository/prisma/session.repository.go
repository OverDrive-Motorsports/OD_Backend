/**
##
## OverDrive 2026
## All Technical rights reserved
##
## session.service.go - Package ports source file for services/auth-service/src/core/ports.
##
*/

package prismaadapter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	db "overdrive/services/auth-service/resources/db"
	"overdrive/services/auth-service/src/core/domain"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type SessionRepository struct {
	client *db.PrismaClient
}

// NewSessionRepository builds and returns a session repository with its required dependencies.
func NewSessionRepository(client *db.PrismaClient) *SessionRepository {
	return &SessionRepository{client: client}
}

func (r *SessionRepository) GetUserSessions(ctx context.Context, userID string) ([]domain.AuthSession, error) {
	rows, err := r.client.AuthSession.FindMany(
		db.AuthSession.UserID.Equals(userID),
	).Exec(ctx)
	if err != nil {
		return nil, err
	}

	sessions := make([]domain.AuthSession, 0, len(rows))
	for _, row := range rows {
		sessions = append(sessions, mapAuthSessionMin(&row))
	}
	return sessions, nil
}

func (r *SessionRepository) GetUserSession(ctx context.Context, userID string, sessionID string) (*domain.AuthSession, error) {
	row, err := r.client.AuthSession.FindFirst(
		db.AuthSession.ID.Equals(sessionID),
		db.AuthSession.UserID.Equals(userID),
	).Exec(ctx)
	if errors.Is(err, db.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}

	session := mapAuthSession(row, "")
	return &session, nil
}

func (r *SessionRepository) GetSessionByID(ctx context.Context, sessionID string) (*domain.AuthSession, error) {
	row, err := r.client.AuthSession.FindUnique(
		db.AuthSession.ID.Equals(sessionID),
	).Exec(ctx)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}

	session := mapAuthSession(row, "")
	return &session, nil
}

func (r *SessionRepository) AddUserSession(ctx context.Context, userID string) (*domain.AuthSession, error) {
	refreshToken, err := generateRefreshToken()
	if err != nil {
		return nil, err
	}

	refreshTokenHash, err := hashRefreshToken(refreshToken)
	if err != nil {
		return nil, err
	}

	row, err := r.client.AuthSession.CreateOne(
		db.AuthSession.RefreshTokenHash.Set(refreshTokenHash),
		db.AuthSession.ExpiresAt.Set(time.Now().Add(domain.SessionLifetime)),
		db.AuthSession.User.Link(db.User.ID.Equals(userID)),
	).Exec(ctx)
	if err != nil {
		return nil, err
	}

	session := mapAuthSession(row, refreshToken)
	return &session, nil
}

// RemoveUserSession deletes the session only when it belongs to userID, and returns
// domain.ErrSessionNotFound when nothing was deleted.
func (r *SessionRepository) RemoveUserSession(ctx context.Context, userID string, sessionID string) error {
	result, err := r.client.AuthSession.FindMany(
		db.AuthSession.UserID.Equals(userID),
		db.AuthSession.ID.Equals(sessionID),
	).Delete().Exec(ctx)
	if err != nil {
		return err
	}
	if result.Count == 0 {
		return domain.ErrSessionNotFound
	}
	return nil
}

func (r *SessionRepository) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	row, err := r.client.User.FindFirst(
		db.User.Email.Equals(email),
		db.User.Email.Mode(db.QueryModeInsensitive),
	).Exec(ctx)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil
		}

		return nil, err
	}

	user := mapUser(row)
	return &user, nil
}

func (r *SessionRepository) GetUserByID(ctx context.Context, userID string) (*domain.User, error) {
	row, err := r.client.User.FindFirst(
		db.User.ID.Equals(userID),
	).Exec(ctx)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil
		}

		return nil, err
	}

	user := mapUser(row)
	return &user, nil
}

// AddUser stores a password account. The email unique constraint is the last word on a taken
// address: when a concurrent registration inserted it first, the violation is
// domain.ErrEmailAlreadyRegistered rather than an internal error.
func (r *SessionRepository) AddUser(ctx context.Context, email string, passwordHash string, username string) (*domain.User, error) {
	row, err := r.client.User.CreateOne(
		db.User.Email.Set(email),
		db.User.DisplayName.Set(username),
		db.User.PasswordHash.Set(passwordHash),
		db.User.EmailVerified.Set(false),
	).Exec(ctx)
	if isEmailViolation(err) {
		return nil, fmt.Errorf("%w: %w", domain.ErrEmailAlreadyRegistered, err)
	}
	if err != nil {
		return nil, err
	}

	user := mapUser(row)
	return &user, nil
}

// GetUserByOAuthAccount returns the user linked to a provider identity, or nil if none is.
func (r *SessionRepository) GetUserByOAuthAccount(ctx context.Context, provider domain.OAuthProviderType, subject string) (*domain.User, error) {
	row, err := r.client.OAuthAccount.FindUnique(
		db.OAuthAccount.ProviderProviderSubject(
			db.OAuthAccount.Provider.Equals(db.ProviderType(provider)),
			db.OAuthAccount.ProviderSubject.Equals(subject),
		),
	).With(
		db.OAuthAccount.User.Fetch(),
	).Exec(ctx)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}

	user := mapUser(row.User())
	return &user, nil
}

// AddOAuthUser creates a password-less user and its OAuthAccount link atomically.
func (r *SessionRepository) AddOAuthUser(ctx context.Context, email string, username string, provider domain.OAuthProviderType, subject string) (*domain.User, error) {
	userID, err := generateUUID()
	if err != nil {
		return nil, err
	}

	createUser := r.client.User.CreateOne(
		db.User.Email.Set(email),
		db.User.DisplayName.Set(username),
		db.User.ID.Set(userID),
	).Tx()
	createAccount := r.client.OAuthAccount.CreateOne(
		db.OAuthAccount.Provider.Set(db.ProviderType(provider)),
		db.OAuthAccount.ProviderSubject.Set(subject),
		db.OAuthAccount.User.Link(db.User.ID.Equals(userID)),
	).Tx()

	if err := r.client.Prisma.Transaction(createUser, createAccount).Exec(ctx); err != nil {
		return nil, r.oauthRegistrationConflict(ctx, email, provider, subject, err)
	}

	user := mapUser(createUser.Result())
	return &user, nil
}

// oauthRegistrationConflict explains a failed OAuth registration. Inside a transaction Prisma
// reports a unique violation only as text, so instead of parsing it, the state is looked up: the
// identity or the email now taken means a concurrent registration won the race (a 409, not a
// 500). Anything else is returned as it came.
func (r *SessionRepository) oauthRegistrationConflict(ctx context.Context, email string, provider domain.OAuthProviderType, subject string, cause error) error {
	if linked, err := r.GetUserByOAuthAccount(ctx, provider, subject); err == nil && linked != nil {
		return fmt.Errorf("%w: %w", domain.ErrOAuthAccountAlreadyLinked, cause)
	}
	if existing, err := r.GetUserByEmail(ctx, email); err == nil && existing != nil {
		return fmt.Errorf("%w: %w", domain.ErrEmailAlreadyRegistered, cause)
	}
	return cause
}

// ConsumeOAuthState records stateID as used. Its primary key makes a second use fail, even by
// a concurrent request on another replica. Expired rows, which no valid state can match any
// more, are deleted on the way.
func (r *SessionRepository) ConsumeOAuthState(ctx context.Context, stateID string, expiresAt time.Time) error {
	_, err := r.client.UsedOAuthState.CreateOne(
		db.UsedOAuthState.ID.Set(stateID),
		db.UsedOAuthState.ExpiresAt.Set(expiresAt),
	).Exec(ctx)
	if err != nil {
		if _, unique := db.IsErrUniqueConstraint(err); unique {
			return domain.ErrInvalidOAuthState
		}
		return err
	}
	if _, err := r.client.UsedOAuthState.FindMany(
		db.UsedOAuthState.ExpiresAt.Before(time.Now()),
	).Delete().Exec(ctx); err != nil {
		log.Printf("oauth: deleting expired used states: %v", err)
	}
	return nil
}

// DeleteUnverifiedUser deletes userID if, and only if, its email is still unverified: the
// condition is part of the delete, so an account verified meanwhile is never removed.
func (r *SessionRepository) DeleteUnverifiedUser(ctx context.Context, userID string) (bool, error) {
	result, err := r.client.User.FindMany(
		db.User.ID.Equals(userID),
		db.User.EmailVerified.Equals(false),
	).Delete().Exec(ctx)
	if err != nil {
		return false, err
	}
	return result.Count > 0, nil
}

// CreateEmailVerification replaces userID's pending verifications with a new one, in one
// transaction, and returns its token. Only the token's SHA-256 is stored.
func (r *SessionRepository) CreateEmailVerification(ctx context.Context, userID string, expiresAt time.Time) (string, error) {
	token, err := generateRefreshToken() // 256 random bits, hex
	if err != nil {
		return "", err
	}
	deletePrevious := r.client.EmailVerification.FindMany(
		db.EmailVerification.UserID.Equals(userID),
	).Delete().Tx()
	create := r.client.EmailVerification.CreateOne(
		db.EmailVerification.TokenDigest.Set(refreshTokenDigest(token)),
		db.EmailVerification.ExpiresAt.Set(expiresAt),
		db.EmailVerification.User.Link(db.User.ID.Equals(userID)),
	).Tx()
	if err := r.client.Prisma.Transaction(deletePrevious, create).Exec(ctx); err != nil {
		return "", err
	}
	return token, nil
}

// GetEmailVerification returns the verification whose token is token, or nil.
func (r *SessionRepository) GetEmailVerification(ctx context.Context, token string) (*domain.EmailVerification, error) {
	row, err := r.client.EmailVerification.FindUnique(
		db.EmailVerification.TokenDigest.Equals(refreshTokenDigest(token)),
	).Exec(ctx)
	if errors.Is(err, db.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &domain.EmailVerification{UserID: row.UserID, ExpiresAt: row.ExpiresAt}, nil
}

// HasLiveEmailVerification reports whether userID has a verification expiring after now.
func (r *SessionRepository) HasLiveEmailVerification(ctx context.Context, userID string, now time.Time) (bool, error) {
	_, err := r.client.EmailVerification.FindFirst(
		db.EmailVerification.UserID.Equals(userID),
		db.EmailVerification.ExpiresAt.After(now),
	).Exec(ctx)
	if errors.Is(err, db.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// MarkEmailVerified confirms userID's email and deletes its verifications, in one transaction,
// so a used link cannot be used again.
func (r *SessionRepository) MarkEmailVerified(ctx context.Context, userID string) error {
	verify := r.client.User.FindUnique(
		db.User.ID.Equals(userID),
	).Update(
		db.User.EmailVerified.Set(true),
	).Tx()
	deleteVerifications := r.client.EmailVerification.FindMany(
		db.EmailVerification.UserID.Equals(userID),
	).Delete().Tx()
	return r.client.Prisma.Transaction(verify, deleteVerifications).Exec(ctx)
}

// isEmailViolation reports whether err is a unique-constraint violation on User.email.
func isEmailViolation(err error) bool {
	violation, unique := db.IsErrUniqueConstraint(err)
	if !unique {
		return false
	}
	for _, field := range violation.Fields {
		if string(field) == string(db.User.Email.Field()) {
			return true
		}
	}
	return false
}

// generateUUID returns a random RFC 4122 version 4 UUID.
func generateUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

func generateRefreshToken() (string, error) {
	randomBytes := make([]byte, 32)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", err
	}

	return hex.EncodeToString(randomBytes), nil
}

// RefreshToken records usedRefreshToken as rotated and stores the hash of a new token, in one
// transaction. The rotated token's digest is a primary key, so when two requests rotate the same
// token concurrently the second transaction fails and the caller gets
// domain.ErrRefreshTokenReused. expiresAt is left untouched: the session lifetime is absolute.
func (r *SessionRepository) RefreshToken(ctx context.Context, sessionID string, usedRefreshToken string) (*domain.AuthSession, error) {
	refreshToken, err := generateRefreshToken()
	if err != nil {
		return nil, err
	}

	refreshTokenHash, err := hashRefreshToken(refreshToken)
	if err != nil {
		return nil, err
	}

	recordRotated := r.client.RotatedRefreshToken.CreateOne(
		db.RotatedRefreshToken.TokenDigest.Set(refreshTokenDigest(usedRefreshToken)),
		db.RotatedRefreshToken.Session.Link(db.AuthSession.ID.Equals(sessionID)),
	).Tx()
	rotate := r.client.AuthSession.FindUnique(
		db.AuthSession.ID.Equals(sessionID),
	).Update(
		db.AuthSession.RefreshTokenHash.Set(refreshTokenHash),
	).Tx()

	if err := r.client.Prisma.Transaction(recordRotated, rotate).Exec(ctx); err != nil {
		// A failed transaction only reports a flattened message (no typed unique-constraint
		// error), so look at the outcome instead: it rolled back, so if usedRefreshToken is
		// recorded as rotated now, another request rotated it first.
		if rotated, lookupErr := r.IsRotatedRefreshToken(ctx, sessionID, usedRefreshToken); lookupErr == nil && rotated {
			return nil, domain.ErrRefreshTokenReused
		}
		return nil, err
	}

	session := mapAuthSession(rotate.Result(), refreshToken)
	return &session, nil
}

// IsRotatedRefreshToken reports whether refreshToken was retired from sessionID by a rotation.
func (r *SessionRepository) IsRotatedRefreshToken(ctx context.Context, sessionID string, refreshToken string) (bool, error) {
	_, err := r.client.RotatedRefreshToken.FindFirst(
		db.RotatedRefreshToken.TokenDigest.Equals(refreshTokenDigest(refreshToken)),
		db.RotatedRefreshToken.SessionID.Equals(sessionID),
	).Exec(ctx)
	if errors.Is(err, db.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// DeleteSession deletes the session (its rotated tokens cascade). A missing session is not an
// error: expiry and reuse revocation may race with a logout or another revocation.
func (r *SessionRepository) DeleteSession(ctx context.Context, sessionID string) error {
	_, err := r.client.AuthSession.FindMany(
		db.AuthSession.ID.Equals(sessionID),
	).Delete().Exec(ctx)
	return err
}

// refreshTokenDigest returns the SHA-256 (hex) of a refresh token, the key of a rotated token.
// A refresh token carries 256 random bits, so unlike a password it needs no slow hash.
func refreshTokenDigest(refreshToken string) string {
	sum := sha256.Sum256([]byte(refreshToken))
	return hex.EncodeToString(sum[:])
}

func hashRefreshToken(refreshToken string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(refreshToken), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}

	return string(hash), nil
}

// mapAuthSession maps db auth session rows into an internal ingestion dataset.
func mapAuthSession(row *db.AuthSessionModel, refreshToken string) domain.AuthSession {
	if refreshToken == "" {
		refreshToken = row.RefreshTokenHash
	}

	return domain.AuthSession{
		ID:           row.ID,
		UserID:       row.UserID,
		RefreshToken: refreshToken,
		ExpiresAt:    row.ExpiresAt,
		CreatedAt:    row.CreatedAt,
	}
}

// mapAuthSession maps db auth session rows into an internal ingestion dataset.
func mapAuthSessionMin(row *db.AuthSessionModel) domain.AuthSession {
	return domain.AuthSession{
		ID:        row.ID,
		ExpiresAt: row.ExpiresAt,
		CreatedAt: row.CreatedAt,
	}
}

// mapUser maps db user rows into an internal user dataset.
func mapUser(row *db.UserModel) domain.User {
	var passwordHash string
	var usesOAuth = false

	// A user without a password can only have been created through an OAuth provider.
	if v, ok := row.PasswordHash(); ok {
		passwordHash = v
	} else {
		usesOAuth = true
	}

	return domain.User{
		ID:            row.ID,
		Email:         row.Email,
		DisplayName:   row.DisplayName,
		PasswordHash:  passwordHash,
		UsesOAuth:     usesOAuth,
		EmailVerified: row.EmailVerified,
		Role:          domain.UserRole(row.Role),
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.UpdatedAt,
	}
}
