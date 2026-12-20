/**
##
## OverDrive 2026
## All Technical rights reserved
##
## auth_usecase_test.go - Package usecases source file for services/auth-service/src/core/usecases.
##
*/

package usecases

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/core/domain"
	"overdrive/shared/authjwt"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// testSigner signs the access tokens of the tests (a fresh Ed25519 key per run).
var testSigner = newTestSigner()

func newTestSigner() *authjwt.Signer {
	private, _ := authjwt.GenerateKey()
	signer, err := authjwt.NewSigner(private)
	if err != nil {
		panic(err)
	}
	return signer
}

// fakeSessionRepository is an in-memory ports.SessionRepository used to exercise
// AuthQueryUseCase without a DB. Each method's behavior is driven by the struct's fields so
// individual tests can configure only what they need.
type fakeSessionRepository struct {
	usersByEmail map[string]*domain.User
	usersByID    map[string]*domain.User
	sessionsByID map[string]*domain.AuthSession

	addUserErr        error
	addUserSessionErr error
	getUserByEmailErr error
	getSessionErr     error
	refreshTokenErr   error
	getUserByIDErr    error

	addedUser    *domain.User
	refreshCalls int

	// verifications are the pending email verifications by token; verifiedUsers the users
	// MarkEmailVerified confirmed; deletedUsers those DeleteUnverifiedUser removed.
	verifications   map[string]domain.EmailVerification
	verifiedUsers   []string
	deletedUsers    []string
	verificationErr error
	// createdVerifications numbers the tokens CreateEmailVerification hands out.
	createdVerifications int

	// rotatedTokens holds the tokens retired by RefreshToken, keyed by session ID then token.
	rotatedTokens   map[string]map[string]bool
	isRotatedErr    error
	deleteErr       error
	deletedSessions []string

	// usersByOAuth is keyed by provider + ":" + subject.
	usersByOAuth    map[string]*domain.User
	addOAuthUserErr error
	addedOAuthUser  *domain.User
	addedOAuthLink  string
	// usedOAuthStates records the consumed states, like the UsedOAuthState table.
	usedOAuthStates      map[string]time.Time
	consumeOAuthStateErr error
}

func (f *fakeSessionRepository) GetUserByOAuthAccount(ctx context.Context, provider domain.OAuthProviderType, subject string) (*domain.User, error) {
	return f.usersByOAuth[string(provider)+":"+subject], nil
}

func (f *fakeSessionRepository) AddOAuthUser(ctx context.Context, email string, username string, provider domain.OAuthProviderType, subject string) (*domain.User, error) {
	if f.addOAuthUserErr != nil {
		return nil, f.addOAuthUserErr
	}
	f.addedOAuthUser = &domain.User{ID: "oauth-user", Email: email, DisplayName: username, UsesOAuth: true}
	f.addedOAuthLink = string(provider) + ":" + subject
	return f.addedOAuthUser, nil
}

func (f *fakeSessionRepository) ConsumeOAuthState(ctx context.Context, stateID string, expiresAt time.Time) error {
	if f.consumeOAuthStateErr != nil {
		return f.consumeOAuthStateErr
	}
	if _, used := f.usedOAuthStates[stateID]; used {
		return domain.ErrInvalidOAuthState
	}
	if f.usedOAuthStates == nil {
		f.usedOAuthStates = map[string]time.Time{}
	}
	f.usedOAuthStates[stateID] = expiresAt
	return nil
}

func (f *fakeSessionRepository) GetUserSessions(ctx context.Context, userID string) ([]domain.AuthSession, error) {
	panic("not used by AuthQueryUseCase")
}

func (f *fakeSessionRepository) GetUserSession(ctx context.Context, userID string, sessionID string) (*domain.AuthSession, error) {
	panic("not used by AuthQueryUseCase")
}

func (f *fakeSessionRepository) GetSessionByID(ctx context.Context, sessionID string) (*domain.AuthSession, error) {
	if f.getSessionErr != nil {
		return nil, f.getSessionErr
	}
	if f.sessionsByID == nil {
		return nil, nil
	}
	session, ok := f.sessionsByID[sessionID]
	if !ok {
		return nil, nil
	}
	return session, nil
}

func (f *fakeSessionRepository) AddUserSession(ctx context.Context, userID string) (*domain.AuthSession, error) {
	if f.addUserSessionErr != nil {
		return nil, f.addUserSessionErr
	}
	return &domain.AuthSession{ID: "session-1", UserID: userID, RefreshToken: "refresh-1"}, nil
}

func (f *fakeSessionRepository) RemoveUserSession(ctx context.Context, userID string, sessionID string) error {
	panic("not used by AuthQueryUseCase")
}

func (f *fakeSessionRepository) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	if f.getUserByEmailErr != nil {
		return nil, f.getUserByEmailErr
	}
	if f.usersByEmail == nil {
		return nil, nil
	}
	user, ok := f.usersByEmail[email]
	if !ok {
		return nil, nil
	}
	return user, nil
}

func (f *fakeSessionRepository) GetUserByID(ctx context.Context, userID string) (*domain.User, error) {
	if f.getUserByIDErr != nil {
		return nil, f.getUserByIDErr
	}
	if f.usersByID == nil {
		return nil, nil
	}
	user, ok := f.usersByID[userID]
	if !ok {
		return nil, nil
	}
	return user, nil
}

func (f *fakeSessionRepository) AddUser(ctx context.Context, email string, passwordHash string, username string) (*domain.User, error) {
	if f.addUserErr != nil {
		return nil, f.addUserErr
	}
	f.addedUser = &domain.User{ID: "new-user", Email: email, PasswordHash: passwordHash, DisplayName: username}
	return f.addedUser, nil
}

func (f *fakeSessionRepository) DeleteUnverifiedUser(ctx context.Context, userID string) (bool, error) {
	for email, user := range f.usersByEmail {
		if user.ID == userID && !user.EmailVerified {
			delete(f.usersByEmail, email)
			f.deletedUsers = append(f.deletedUsers, userID)
			return true, nil
		}
	}
	return false, nil
}

// CreateEmailVerification replaces userID's verifications with one whose token is
// "token-<n>", n counting the verifications created.
func (f *fakeSessionRepository) CreateEmailVerification(ctx context.Context, userID string, expiresAt time.Time) (string, error) {
	if f.verificationErr != nil {
		return "", f.verificationErr
	}
	if f.verifications == nil {
		f.verifications = map[string]domain.EmailVerification{}
	}
	for token, v := range f.verifications {
		if v.UserID == userID {
			delete(f.verifications, token)
		}
	}
	f.createdVerifications++
	token := fmt.Sprintf("token-%d", f.createdVerifications)
	f.verifications[token] = domain.EmailVerification{UserID: userID, ExpiresAt: expiresAt}
	return token, nil
}

func (f *fakeSessionRepository) GetEmailVerification(ctx context.Context, token string) (*domain.EmailVerification, error) {
	if f.verificationErr != nil {
		return nil, f.verificationErr
	}
	v, ok := f.verifications[token]
	if !ok {
		return nil, nil
	}
	return &v, nil
}

func (f *fakeSessionRepository) HasLiveEmailVerification(ctx context.Context, userID string, now time.Time) (bool, error) {
	for _, v := range f.verifications {
		if v.UserID == userID && now.Before(v.ExpiresAt) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeSessionRepository) MarkEmailVerified(ctx context.Context, userID string) error {
	if f.verificationErr != nil {
		return f.verificationErr
	}
	f.verifiedUsers = append(f.verifiedUsers, userID)
	for token, v := range f.verifications {
		if v.UserID == userID {
			delete(f.verifications, token)
		}
	}
	return nil
}

// RefreshToken behaves like the Prisma repository: an already-rotated token is refused with
// ErrRefreshTokenReused, otherwise it is recorded as rotated. expiresAt is carried over.
func (f *fakeSessionRepository) RefreshToken(ctx context.Context, sessionID string, usedRefreshToken string) (*domain.AuthSession, error) {
	f.refreshCalls++
	if f.refreshTokenErr != nil {
		return nil, f.refreshTokenErr
	}
	if f.rotatedTokens[sessionID][usedRefreshToken] {
		return nil, domain.ErrRefreshTokenReused
	}
	if f.rotatedTokens == nil {
		f.rotatedTokens = map[string]map[string]bool{}
	}
	if f.rotatedTokens[sessionID] == nil {
		f.rotatedTokens[sessionID] = map[string]bool{}
	}
	f.rotatedTokens[sessionID][usedRefreshToken] = true
	rotated := &domain.AuthSession{ID: sessionID, UserID: "user-1", RefreshToken: "new-refresh-token"}
	if existing := f.sessionsByID[sessionID]; existing != nil {
		rotated.UserID, rotated.CreatedAt, rotated.ExpiresAt = existing.UserID, existing.CreatedAt, existing.ExpiresAt
		hash, err := bcrypt.GenerateFromPassword([]byte(rotated.RefreshToken), bcrypt.MinCost)
		if err != nil {
			return nil, err
		}
		stored := *existing
		stored.RefreshToken = string(hash)
		f.sessionsByID[sessionID] = &stored
	}
	return rotated, nil
}

func (f *fakeSessionRepository) IsRotatedRefreshToken(ctx context.Context, sessionID string, refreshToken string) (bool, error) {
	if f.isRotatedErr != nil {
		return false, f.isRotatedErr
	}
	return f.rotatedTokens[sessionID][refreshToken], nil
}

func (f *fakeSessionRepository) DeleteSession(ctx context.Context, sessionID string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedSessions = append(f.deletedSessions, sessionID)
	delete(f.sessionsByID, sessionID)
	return nil
}

// liveSession returns a session created an hour ago, within its lifetime, whose refresh token
// hashes to hash.
func liveSession(id string, userID string, hash string) *domain.AuthSession {
	created := time.Now().Add(-time.Hour)
	return &domain.AuthSession{ID: id, UserID: userID, RefreshToken: hash, CreatedAt: created, ExpiresAt: created.Add(domain.SessionLifetime)}
}

func mustHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt.GenerateFromPassword failed: %v", err)
	}
	return string(hash)
}

// TestLogin_Success proves a matching email+password combination returns a populated
// LoginResponse including a session created via AddUserSession.
func TestLogin_Success(t *testing.T) {
	hash := mustHash(t, "correct-password")
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: hash, EmailVerified: true},
		},
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	resp, err := uc.Login(context.Background(), "user@example.com", "correct-password")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resp.Token == "" || resp.SessionID != "session-1" || resp.RefreshToken != "refresh-1" {
		t.Fatalf("unexpected login response: %+v", resp)
	}
}

// TestLogin_WrongPasswordAndUnknownEmail_ProduceIdenticalError is the anti-enumeration
// regression test: an existing user with a wrong password and a wholly unknown email must
// resolve to the exact same sentinel error, so a client-facing message can never leak which
// case actually happened.
func TestLogin_WrongPasswordAndUnknownEmail_ProduceIdenticalError(t *testing.T) {
	hash := mustHash(t, "correct-password")
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: hash, EmailVerified: true},
		},
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	_, wrongPasswordErr := uc.Login(context.Background(), "user@example.com", "wrong-password")
	_, unknownEmailErr := uc.Login(context.Background(), "nobody@example.com", "whatever")

	if !errors.Is(wrongPasswordErr, domain.ErrInvalidCredentials) {
		t.Fatalf("expected wrong password to yield ErrInvalidCredentials, got %v", wrongPasswordErr)
	}
	if !errors.Is(unknownEmailErr, domain.ErrInvalidCredentials) {
		t.Fatalf("expected unknown email to yield ErrInvalidCredentials, got %v", unknownEmailErr)
	}
	if wrongPasswordErr != unknownEmailErr {
		t.Fatalf("expected both failure modes to return the identical sentinel value: wrongPassword=%v unknownEmail=%v", wrongPasswordErr, unknownEmailErr)
	}
}

// TestRegister_Success proves a new email registers cleanly: the password is hashed, no session
// is opened (the email must be confirmed first), and the answer says so.
func TestRegister_Success(t *testing.T) {
	repo := &fakeSessionRepository{addUserSessionErr: errors.New("no session before verification")}
	uc := NewAuthQueryUseCase(repo, testSigner)
	withRecordingMailer(uc)

	resp, err := uc.Register(context.Background(), "new@example.com", "password123", "newuser")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resp == nil || !resp.EmailVerificationRequired {
		t.Fatalf("unexpected register response: %+v", resp)
	}
	if repo.addedUser == nil || repo.addedUser.Email != "new@example.com" {
		t.Fatalf("expected AddUser to be called with the new email, got %+v", repo.addedUser)
	}
	if repo.addedUser.PasswordHash == "password123" {
		t.Fatalf("expected password to be hashed before storage, got plaintext")
	}
}

// TestRegister_DuplicateEmail proves an already-registered email is rejected with
// ErrEmailAlreadyRegistered without attempting to create a duplicate account.
func TestRegister_DuplicateEmail(t *testing.T) {
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"existing@example.com": {ID: "user-1", Email: "existing@example.com", EmailVerified: true},
		},
	}
	uc := NewAuthQueryUseCase(repo, testSigner)
	withRecordingMailer(uc)

	_, err := uc.Register(context.Background(), "existing@example.com", "password123", "someone")
	if !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		t.Fatalf("expected ErrEmailAlreadyRegistered, got %v", err)
	}
	if repo.addedUser != nil {
		t.Fatalf("expected AddUser to never be called for a duplicate email")
	}
}

// TestRefresh_Success proves a valid sessionID+refreshToken pair returns a new token pair.
func TestRefresh_Success(t *testing.T) {
	refreshToken := "correct-refresh-token"
	hash := mustHash(t, refreshToken)
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", hash),
		},
		usersByID: map[string]*domain.User{
			"user-1": {ID: "user-1", Email: "user@example.com"},
		},
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	resp, err := uc.Refresh(context.Background(), refreshToken, "session-1")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if resp.Token == "" || resp.RefreshToken != "new-refresh-token" {
		t.Fatalf("unexpected refresh response: %+v", resp)
	}
	if repo.refreshCalls != 1 {
		t.Fatalf("expected RefreshToken to be called exactly once, got %d", repo.refreshCalls)
	}
}

// TestRefresh_UnknownSession proves a sessionID that resolves to no session at all yields
// ErrInvalidSession.
func TestRefresh_UnknownSession(t *testing.T) {
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testSigner)

	_, err := uc.Refresh(context.Background(), "any-token", "missing-session")
	if !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("expected ErrInvalidSession, got %v", err)
	}
}

// TestRefresh_WrongRefreshToken proves a session that exists but whose stored refresh token
// hash does not match the supplied token yields the distinct ErrInvalidToken (not
// ErrInvalidSession) - a session ID is not itself a guessable account identifier, so this
// case is allowed to be distinguishable from "unknown session", unlike Login's anti-enumeration
// requirement.
func TestRefresh_WrongRefreshToken(t *testing.T) {
	hash := mustHash(t, "correct-refresh-token")
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", hash),
		},
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	_, err := uc.Refresh(context.Background(), "wrong-refresh-token", "session-1")
	if !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

// TestRefresh_UserMissing proves that when the session's owning user can no longer be found
// (e.g. deleted), Refresh reports ErrInvalidSession rather than leaking an internal error.
func TestRefresh_UserMissing(t *testing.T) {
	refreshToken := "correct-refresh-token"
	hash := mustHash(t, refreshToken)
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", hash),
		},
		// usersByID intentionally left nil/empty: GetUserByID resolves to (nil, nil).
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	_, err := uc.Refresh(context.Background(), refreshToken, "session-1")
	if !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("expected ErrInvalidSession when the session's user no longer exists, got %v", err)
	}
}

// TestAccessToken_CarriesRoleFromDatabase proves login and refresh issue the account's role in
// the `role` claim, read from the database each time (a promotion applies at the next refresh),
// and that an empty or unknown stored role is issued as "user", never as a privilege.
func TestAccessToken_CarriesRoleFromDatabase(t *testing.T) {
	verifier, err := authjwt.NewVerifierFromKeys(testSigner.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	roleOf := func(token string) string {
		t.Helper()
		claims, err := verifier.VerifyClaims(token)
		if err != nil {
			t.Fatalf("issued token does not verify: %v", err)
		}
		return claims.Role
	}

	hash := mustHash(t, "correct-password")
	for stored, want := range map[domain.UserRole]string{
		domain.RoleAdmin: authjwt.RoleAdmin,
		domain.RoleUser:  authjwt.RoleUser,
		"":               authjwt.RoleUser,
		"superuser":      authjwt.RoleUser,
	} {
		repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{
			"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: hash, Role: stored, EmailVerified: true},
		}}
		resp, err := NewAuthQueryUseCase(repo, testSigner).Login(context.Background(), "user@example.com", "correct-password")
		if err != nil {
			t.Fatalf("login (role %q): %v", stored, err)
		}
		if got := roleOf(resp.Token); got != want {
			t.Fatalf("login with stored role %q: claim = %q, want %q", stored, got, want)
		}
	}

	refreshToken := "correct-refresh-token"
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", mustHash(t, refreshToken)),
		},
		usersByID: map[string]*domain.User{
			"user-1": {ID: "user-1", Email: "user@example.com", Role: domain.RoleAdmin},
		},
	}
	resp, err := NewAuthQueryUseCase(repo, testSigner).Refresh(context.Background(), refreshToken, "session-1")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if got := roleOf(resp.Token); got != authjwt.RoleAdmin {
		t.Fatalf("refresh after promotion: claim = %q, want admin", got)
	}
}

// TestJWTRoundTrip_SameSecret proves a token generated by generateJWT can be verified by
// VerifyToken against the same secret, and returns the exact user ID that was signed in.
func TestJWTRoundTrip_SameSecret(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner)

	token, err := uc.generateJWT(&domain.User{ID: "user-42", Email: "user42@example.com"})
	if err != nil {
		t.Fatalf("generateJWT failed: %v", err)
	}

	userID, err := uc.VerifyToken(token)
	if err != nil {
		t.Fatalf("VerifyToken failed: %v", err)
	}
	if userID != "user-42" {
		t.Fatalf("expected userID 'user-42', got %q", userID)
	}
}

// TestJWTRoundTrip_DifferentSecret proves a token signed with one instance's key is rejected by
// an instance configured with another key: each environment's tokens are its own.
func TestJWTRoundTrip_DifferentSecret(t *testing.T) {
	issuer := NewAuthQueryUseCase(&fakeSessionRepository{}, newTestSigner())
	verifier := NewAuthQueryUseCase(&fakeSessionRepository{}, newTestSigner())

	token, err := issuer.generateJWT(&domain.User{ID: "user-1", Email: "user@example.com"})
	if err != nil {
		t.Fatalf("generateJWT failed: %v", err)
	}

	if _, err := verifier.VerifyToken(token); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected a token signed with a different secret to be rejected with ErrInvalidToken, got %v", err)
	}
}

// TestVerifyToken_MalformedInputsRejectedWithoutPanic proves VerifyToken handles garbage
// input safely - an empty string, a non-JWT string, and a token signed with an unexpected
// algorithm (alg confusion) must all be rejected, not panic.
func TestVerifyToken_MalformedInputsRejectedWithoutPanic(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner)

	cases := map[string]string{
		"empty string":   "",
		"garbage string": "not-a-jwt-at-all",
		"two-part token": "onlyonedot.here",
	}

	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("VerifyToken panicked on input %q: %v", token, r)
				}
			}()
			if _, err := uc.VerifyToken(token); err == nil {
				t.Fatalf("expected an error for malformed token %q, got nil", token)
			}
		})
	}
}

// TestVerifyToken_RejectsUnexpectedSigningAlgorithm proves a token signed with a different
// algorithm than the one VerifyToken restricts to (EdDSA) is rejected, guarding against
// alg-confusion style attacks.
func TestVerifyToken_RejectsUnexpectedSigningAlgorithm(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testSigner)

	claims := jwt.MapClaims{"sub": "user-1"}
	token := jwt.NewWithClaims(jwt.SigningMethodHS384, claims)
	signed, err := token.SignedString([]byte("a-shared-secret-long-enough-for-hs384-keys-0123456789"))
	if err != nil {
		t.Fatalf("failed to sign token with HS384: %v", err)
	}

	if _, err := uc.VerifyToken(signed); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for an unexpected signing algorithm, got %v", err)
	}
}

// TestHashPassword_RoundTrip proves hashPassword produces a hash distinct from the input
// plaintext, and that bcrypt.CompareHashAndPassword against the original password succeeds.
func TestHashPassword_RoundTrip(t *testing.T) {
	hash, err := hashPassword("my-secret-password")
	if err != nil {
		t.Fatalf("hashPassword failed: %v", err)
	}
	if hash == "my-secret-password" {
		t.Fatalf("expected hash to differ from plaintext input")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("my-secret-password")); err != nil {
		t.Fatalf("expected the generated hash to validate against the original password: %v", err)
	}
}

// TestHashPassword_TooLongPasswordErrors proves hashPassword surfaces bcrypt's real error for
// a password exceeding its 72-byte limit, rather than silently truncating or panicking.
func TestHashPassword_TooLongPasswordErrors(t *testing.T) {
	tooLong := strings.Repeat("a", 100)
	if _, err := hashPassword(tooLong); err == nil {
		t.Fatalf("expected an error for a password exceeding bcrypt's length limit")
	}
}

// TestLogin_AddUserSessionFailure proves a repository failure while creating the session (after
// credentials already validated) is propagated to the caller.
func TestLogin_AddUserSessionFailure(t *testing.T) {
	hash := mustHash(t, "correct-password")
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: hash, EmailVerified: true},
		},
		addUserSessionErr: errors.New("db unavailable"),
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Login(context.Background(), "user@example.com", "correct-password"); err == nil {
		t.Fatalf("expected the repository error to propagate")
	}
}

// TestRegister_GetUserByEmailFailure proves a repository failure while checking for an
// existing email is propagated rather than treated as "email available".
func TestRegister_GetUserByEmailFailure(t *testing.T) {
	repo := &fakeSessionRepository{getUserByEmailErr: errors.New("db unavailable")}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Register(context.Background(), "new@example.com", "password123", "name"); !errors.Is(err, repo.getUserByEmailErr) {
		t.Fatalf("expected the repository error to propagate, got %v", err)
	}
}

// TestRegister_AddUserFailure proves a repository failure while creating the new user is
// propagated to the caller, and that losing a concurrent registration (the repository reports
// ErrEmailAlreadyRegistered from the unique constraint) is reported as such.
func TestRegister_AddUserFailure(t *testing.T) {
	for _, repoErr := range []error{errors.New("db unavailable"), domain.ErrEmailAlreadyRegistered} {
		repo := &fakeSessionRepository{addUserErr: repoErr}
		uc := NewAuthQueryUseCase(repo, testSigner)
		withRecordingMailer(uc)

		if _, err := uc.Register(context.Background(), "new@example.com", "password123", "name"); !errors.Is(err, repoErr) {
			t.Fatalf("expected %v to propagate, got %v", repoErr, err)
		}
	}
}

// TestRegister_RejectsInvalidFields proves each invalid field is refused with a ValidationError
// on that field before the repository is touched: no lookup, no hash, no account.
func TestRegister_RejectsInvalidFields(t *testing.T) {
	cases := []struct {
		name, email, password, username, field string
	}{
		{"empty email", "", "password123", "name", domain.FieldEmail},
		{"malformed email", "not-an-email", "password123", "name", domain.FieldEmail},
		{"empty password", "new@example.com", "", "name", domain.FieldPassword},
		{"short password", "new@example.com", "short", "name", domain.FieldPassword},
		{"password over bcrypt's 72 bytes", "new@example.com", strings.Repeat("a", 73), "name", domain.FieldPassword},
		{"empty username", "new@example.com", "password123", "", domain.FieldUsername},
		{"blank username", "new@example.com", "password123", "   ", domain.FieldUsername},
		{"long username", "new@example.com", "password123", strings.Repeat("a", 51), domain.FieldUsername},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeSessionRepository{getUserByEmailErr: errors.New("repository must not be reached")}
			uc := NewAuthQueryUseCase(repo, testSigner)

			_, err := uc.Register(context.Background(), tc.email, tc.password, tc.username)
			var invalid *domain.ValidationError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Fatalf("err = %v, want a ValidationError on %s", err, tc.field)
			}
			if repo.addedUser != nil {
				t.Fatal("an account was created from invalid input")
			}
		})
	}
}

// TestRegister_NormalisesEmailAndUsername proves the account is stored under the trimmed,
// lower-cased email and the trimmed username, and that the duplicate check uses the same form,
// so "  New@Example.COM" collides with an existing "new@example.com".
func TestRegister_NormalisesEmailAndUsername(t *testing.T) {
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testSigner)
	withRecordingMailer(uc)

	if _, err := uc.Register(context.Background(), "  New@Example.COM ", "password123", "  Speedy  "); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if repo.addedUser.Email != "new@example.com" || repo.addedUser.DisplayName != "Speedy" {
		t.Fatalf("stored email %q username %q, want new@example.com / Speedy", repo.addedUser.Email, repo.addedUser.DisplayName)
	}

	repo = &fakeSessionRepository{usersByEmail: map[string]*domain.User{
		"new@example.com": {ID: "existing", Email: "new@example.com", EmailVerified: true},
	}}
	uc = NewAuthQueryUseCase(repo, testSigner)
	withRecordingMailer(uc)
	if _, err := uc.Register(context.Background(), "  New@Example.COM ", "password123", "Speedy"); !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		t.Fatalf("differently-cased duplicate: err = %v, want ErrEmailAlreadyRegistered", err)
	}
}

// TestLogin_NormalisesEmail proves login looks the account up under the trimmed, lower-cased
// email, so it works whatever case the user types.
func TestLogin_NormalisesEmail(t *testing.T) {
	repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{
		"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: mustHash(t, "correct-password"), EmailVerified: true},
	}}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Login(context.Background(), " User@Example.COM ", "correct-password"); err != nil {
		t.Fatalf("Login with a differently-cased email: %v", err)
	}
}

// TestRefresh_RefreshTokenFailure proves a repository failure while rotating the refresh
// token is propagated to the caller.
func TestRefresh_RefreshTokenFailure(t *testing.T) {
	refreshToken := "correct-refresh-token"
	hash := mustHash(t, refreshToken)
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", hash),
		},
		refreshTokenErr: errors.New("db unavailable"),
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Refresh(context.Background(), refreshToken, "session-1"); err == nil {
		t.Fatalf("expected the repository error to propagate")
	}
}

// TestRefresh_GetUserByIDFailure proves a repository failure while re-fetching the session's
// owning user is propagated to the caller.
func TestRefresh_GetUserByIDFailure(t *testing.T) {
	refreshToken := "correct-refresh-token"
	hash := mustHash(t, refreshToken)
	repo := &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": liveSession("session-1", "user-1", hash),
		},
		getUserByIDErr: errors.New("db unavailable"),
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Refresh(context.Background(), refreshToken, "session-1"); err == nil {
		t.Fatalf("expected the repository error to propagate")
	}
}

// TestLogin_OAuthOnlyAccountRefusesPassword proves a password login on an account created by
// an OAuth provider (no password hash) is refused with the same ErrInvalidCredentials as a
// wrong password, whatever the password, the empty one included, and opens no session.
func TestLogin_OAuthOnlyAccountRefusesPassword(t *testing.T) {
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"oauth@example.com": {ID: "oauth-user", Email: "oauth@example.com", PasswordHash: "", UsesOAuth: true},
		},
		addUserSessionErr: errors.New("a session must not be opened"),
	}
	uc := NewAuthQueryUseCase(repo, testSigner)

	for _, password := range []string{"", "any-password"} {
		resp, err := uc.Login(context.Background(), "oauth@example.com", password)
		if !errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("password %q: err = %v, want the ErrInvalidCredentials sentinel", password, err)
		}
		if resp != nil {
			t.Fatalf("password %q: unexpected response %+v", password, resp)
		}
	}
}

// fixedClock returns a clock stopped at now, for AuthQueryUseCase.now.
func fixedClock(now time.Time) func() time.Time {
	return func() time.Time { return now }
}

// sessionFixture returns a repository holding session-1 of user-1, whose refresh token is
// refreshToken, created at created with the absolute lifetime.
func sessionFixture(t *testing.T, refreshToken string, created time.Time) *fakeSessionRepository {
	t.Helper()
	return &fakeSessionRepository{
		sessionsByID: map[string]*domain.AuthSession{
			"session-1": {
				ID: "session-1", UserID: "user-1", RefreshToken: mustHash(t, refreshToken),
				CreatedAt: created, ExpiresAt: created.Add(domain.SessionLifetime),
			},
		},
		usersByID: map[string]*domain.User{"user-1": {ID: "user-1", Email: "user@example.com"}},
	}
}

// TestRefresh_KeepsAbsoluteExpiry proves refreshing rotates the token but never extends the
// session: the expiresAt returned is the one fixed at creation.
func TestRefresh_KeepsAbsoluteExpiry(t *testing.T) {
	created := time.Now().Add(-80 * 24 * time.Hour)
	repo := sessionFixture(t, "token-a", created)
	uc := NewAuthQueryUseCase(repo, testSigner)

	resp, err := uc.Refresh(context.Background(), "token-a", "session-1")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !resp.ExpiresAt.Equal(created.Add(domain.SessionLifetime)) {
		t.Fatalf("expiresAt = %v, want the creation-time expiry %v", resp.ExpiresAt, created.Add(domain.SessionLifetime))
	}
}

// TestRefresh_ExpiredSessionIsRejectedAndDeleted proves a refresh past expiresAt, or past the
// absolute lifetime when an older row carries a later expiresAt, is refused with
// ErrSessionExpired, deletes the session, and rotates nothing - even with the right token.
func TestRefresh_ExpiredSessionIsRejectedAndDeleted(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := map[string]func(*domain.AuthSession){
		"past expiresAt": func(*domain.AuthSession) {},
		"past the lifetime, extended expiresAt": func(s *domain.AuthSession) {
			s.ExpiresAt = s.ExpiresAt.Add(365 * 24 * time.Hour)
		},
	}
	for name, adjust := range cases {
		t.Run(name, func(t *testing.T) {
			repo := sessionFixture(t, "token-a", created)
			adjust(repo.sessionsByID["session-1"])
			uc := NewAuthQueryUseCase(repo, testSigner)
			uc.now = fixedClock(created.Add(domain.SessionLifetime + time.Minute))

			_, err := uc.Refresh(context.Background(), "token-a", "session-1")
			if !errors.Is(err, domain.ErrSessionExpired) {
				t.Fatalf("expected ErrSessionExpired, got %v", err)
			}
			if len(repo.deletedSessions) != 1 || repo.deletedSessions[0] != "session-1" {
				t.Fatalf("expected the expired session to be deleted, got %v", repo.deletedSessions)
			}
			if repo.refreshCalls != 0 {
				t.Fatalf("expected no rotation of an expired session, got %d", repo.refreshCalls)
			}
		})
	}
}

// TestRefresh_ExpiredSessionDeleteFailureStillRejects proves a failed deletion does not turn
// the expiry into a success: the error still matches ErrSessionExpired and carries the cause.
func TestRefresh_ExpiredSessionDeleteFailureStillRejects(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	repo := sessionFixture(t, "token-a", created)
	repo.deleteErr = errors.New("db unavailable")
	uc := NewAuthQueryUseCase(repo, testSigner)
	uc.now = fixedClock(created.Add(domain.SessionLifetime))

	_, err := uc.Refresh(context.Background(), "token-a", "session-1")
	if !errors.Is(err, domain.ErrSessionExpired) || !errors.Is(err, repo.deleteErr) {
		t.Fatalf("expected ErrSessionExpired joined with the delete error, got %v", err)
	}
}

// TestRefresh_RotatedTokenReuseRevokesSession proves presenting a refresh token again after it
// was rotated out revokes the whole session: the reuse is refused with ErrRefreshTokenReused,
// and the legitimate holder's new token stops working too.
func TestRefresh_RotatedTokenReuseRevokesSession(t *testing.T) {
	repo := sessionFixture(t, "token-a", time.Now().Add(-time.Hour))
	uc := NewAuthQueryUseCase(repo, testSigner)

	first, err := uc.Refresh(context.Background(), "token-a", "session-1")
	if err != nil {
		t.Fatalf("first refresh: %v", err)
	}

	if _, err := uc.Refresh(context.Background(), "token-a", "session-1"); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("expected ErrRefreshTokenReused on reuse, got %v", err)
	}
	if len(repo.deletedSessions) != 1 || repo.deletedSessions[0] != "session-1" {
		t.Fatalf("expected the session to be revoked, got %v", repo.deletedSessions)
	}
	if _, err := uc.Refresh(context.Background(), first.RefreshToken, "session-1"); !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("expected the rotated-in token to die with the session, got %v", err)
	}
}

// TestRefresh_ConcurrentRotationIsReuse proves that when the repository reports the token was
// rotated by a concurrent request (same token used twice), the session is revoked.
func TestRefresh_ConcurrentRotationIsReuse(t *testing.T) {
	repo := sessionFixture(t, "token-a", time.Now().Add(-time.Hour))
	repo.rotatedTokens = map[string]map[string]bool{"session-1": {"token-a": true}}
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Refresh(context.Background(), "token-a", "session-1"); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("expected ErrRefreshTokenReused, got %v", err)
	}
	if len(repo.deletedSessions) != 1 {
		t.Fatalf("expected the session to be revoked, got %v", repo.deletedSessions)
	}
}

// TestRefresh_UnknownTokenDoesNotRevoke proves a token that was never issued to the session is
// a plain ErrInvalidToken: it leaves the session alone, so guessing cannot log a user out.
func TestRefresh_UnknownTokenDoesNotRevoke(t *testing.T) {
	repo := sessionFixture(t, "token-a", time.Now().Add(-time.Hour))
	uc := NewAuthQueryUseCase(repo, testSigner)

	if _, err := uc.Refresh(context.Background(), "never-issued", "session-1"); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
	if len(repo.deletedSessions) != 0 {
		t.Fatalf("expected no revocation, got %v", repo.deletedSessions)
	}
}

// TestRefresh_RotatedLookupFailure proves a repository failure while checking for reuse is
// propagated, not mistaken for a mere wrong token.
func TestRefresh_RotatedLookupFailure(t *testing.T) {
	repo := sessionFixture(t, "token-a", time.Now().Add(-time.Hour))
	repo.isRotatedErr = errors.New("db unavailable")
	uc := NewAuthQueryUseCase(repo, testSigner)

	_, err := uc.Refresh(context.Background(), "other-token", "session-1")
	if !errors.Is(err, repo.isRotatedErr) {
		t.Fatalf("expected the repository error, got %v", err)
	}
}

// TestLogout covers every outcome of Logout: the current token revokes the session; an unknown
// or expired session is already logged out; a wrong token changes nothing; a rotated-out token
// revokes the session but is reported; a failed deletion is propagated.
func TestLogout(t *testing.T) {
	created := time.Now().Add(-time.Hour)
	cases := []struct {
		name        string
		setup       func(*fakeSessionRepository, *AuthQueryUseCase)
		token       string
		sessionID   string
		wantErr     error
		wantDeleted bool
	}{
		{name: "current token", token: "token-a", sessionID: "session-1", wantDeleted: true},
		{name: "unknown session", token: "token-a", sessionID: "missing"},
		{
			name: "expired session", token: "token-a", sessionID: "session-1", wantDeleted: true,
			setup: func(_ *fakeSessionRepository, uc *AuthQueryUseCase) {
				uc.now = fixedClock(created.Add(domain.SessionLifetime))
			},
		},
		{name: "wrong token", token: "never-issued", sessionID: "session-1", wantErr: domain.ErrInvalidToken},
		{
			name: "rotated token", token: "token-old", sessionID: "session-1", wantErr: domain.ErrRefreshTokenReused, wantDeleted: true,
			setup: func(repo *fakeSessionRepository, _ *AuthQueryUseCase) {
				repo.rotatedTokens = map[string]map[string]bool{"session-1": {"token-old": true}}
			},
		},
		{
			name: "delete failure", token: "token-a", sessionID: "session-1", wantErr: errors.New("db unavailable"),
			setup: func(repo *fakeSessionRepository, _ *AuthQueryUseCase) {
				repo.deleteErr = errors.New("db unavailable")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := sessionFixture(t, "token-a", created)
			uc := NewAuthQueryUseCase(repo, testSigner)
			if tc.setup != nil {
				tc.setup(repo, uc)
			}

			err := uc.Logout(context.Background(), tc.token, tc.sessionID)
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("expected success, got %v", err)
			case tc.wantErr != nil && (err == nil || !errors.Is(err, tc.wantErr) && err.Error() != tc.wantErr.Error()):
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
			if deleted := len(repo.deletedSessions) == 1; deleted != tc.wantDeleted {
				t.Fatalf("session deleted = %v, want %v", deleted, tc.wantDeleted)
			}
			if repo.refreshCalls != 0 {
				t.Fatalf("logout must not rotate the token")
			}
		})
	}
}

// TestLogin_EveryRefusalComparesOneHash is the timing anti-enumeration test (SEC-09): an
// unknown email, an OAuth-only account and a wrong password each cost exactly one bcrypt
// comparison, the first two against the dummy hash, so no path answers faster than the others.
func TestLogin_EveryRefusalComparesOneHash(t *testing.T) {
	realHash := mustHash(t, "correct-password")
	repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{
		"user@example.com":  {ID: "user-1", Email: "user@example.com", PasswordHash: realHash, EmailVerified: true},
		"oauth@example.com": {ID: "oauth-user", Email: "oauth@example.com", UsesOAuth: true},
	}}
	cases := map[string]struct {
		email, password string
		wantHash        []byte
	}{
		"unknown email":      {"nobody@example.com", "any-password", dummyPasswordHash()},
		"oauth-only account": {"oauth@example.com", "any-password", dummyPasswordHash()},
		"empty password":     {"nobody@example.com", "", dummyPasswordHash()},
		"wrong password":     {"user@example.com", "wrong-password", []byte(realHash)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			uc := NewAuthQueryUseCase(repo, testSigner)
			var compared [][]byte
			uc.comparePassword = func(hash []byte, password []byte) error {
				compared = append(compared, hash)
				return bcrypt.CompareHashAndPassword(hash, password)
			}

			if _, err := uc.Login(context.Background(), tc.email, tc.password); !errors.Is(err, domain.ErrInvalidCredentials) {
				t.Fatalf("err = %v, want ErrInvalidCredentials", err)
			}
			if len(compared) != 1 || string(compared[0]) != string(tc.wantHash) {
				t.Fatalf("compared %d hashes (%q), want exactly one: %q", len(compared), compared, tc.wantHash)
			}
		})
	}
}

// TestDummyPasswordHash_CostsLikeARealHash proves the dummy hash uses the cost of real password
// hashes (so comparing against it takes as long), is stable across calls, and matches no
// password, the empty one included.
func TestDummyPasswordHash_CostsLikeARealHash(t *testing.T) {
	real, err := hashPassword("some-password")
	if err != nil {
		t.Fatal(err)
	}
	realCost, _ := bcrypt.Cost([]byte(real))
	dummyCost, err := bcrypt.Cost(dummyPasswordHash())
	if err != nil || dummyCost != realCost {
		t.Fatalf("dummy cost = %d (err %v), want the real hash cost %d", dummyCost, err, realCost)
	}
	first := dummyPasswordHash()
	if string(first) != string(dummyPasswordHash()) {
		t.Fatal("dummy hash changes between calls")
	}
	for _, password := range []string{"", "password", "some-password"} {
		if bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password)) == nil {
			t.Fatalf("dummy hash matches %q", password)
		}
	}
}

// TestLogin_UnknownEmailTakesAsLongAsWrongPassword is a coarse end-to-end check of SEC-09 with
// real bcrypt hashes at the production cost: the fastest unknown-email login must take at least
// half the time of the fastest wrong-password one (before the fix it took ~0% of it). Minimums
// over a few runs filter scheduler noise.
func TestLogin_UnknownEmailTakesAsLongAsWrongPassword(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test: skipped with -short")
	}
	realHash, err := hashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{
		"user@example.com": {ID: "user-1", Email: "user@example.com", PasswordHash: realHash, EmailVerified: true},
	}}
	uc := NewAuthQueryUseCase(repo, testSigner)
	dummyPasswordHash() // computed outside the measurement

	fastest := func(email string) time.Duration {
		best := time.Duration(1<<63 - 1)
		for i := 0; i < 3; i++ {
			start := time.Now()
			_, _ = uc.Login(context.Background(), email, "wrong-password")
			best = min(best, time.Since(start))
		}
		return best
	}
	known, unknown := fastest("user@example.com"), fastest("nobody@example.com")
	if unknown < known/2 {
		t.Fatalf("unknown email took %v, wrong password %v: the timing reveals which emails exist", unknown, known)
	}
}

// TestLogin_OAuthOnlyAccountRefusedExplicitly is the FUNC-12 test: an OAuth-only account is
// refused because it is one (User.UsesOAuth), not because bcrypt fails on its empty hash. Even
// with a comparison that accepts everything, and even with a stored hash that matches, the login
// is ErrInvalidCredentials, opens no session, and still costs one comparison against the dummy.
func TestLogin_OAuthOnlyAccountRefusedExplicitly(t *testing.T) {
	for name, user := range map[string]*domain.User{
		"no password hash":           {ID: "oauth-user", Email: "oauth@example.com", UsesOAuth: true},
		"stray matching hash on row": {ID: "oauth-user", Email: "oauth@example.com", UsesOAuth: true, PasswordHash: mustHash(t, "any-password")},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &fakeSessionRepository{
				usersByEmail:      map[string]*domain.User{"oauth@example.com": user},
				addUserSessionErr: errors.New("a session must not be opened"),
			}
			uc := NewAuthQueryUseCase(repo, testSigner)
			var compared [][]byte
			uc.comparePassword = func(hash []byte, _ []byte) error {
				compared = append(compared, hash)
				return nil // a comparison that never fails: the refusal must not depend on it
			}

			resp, err := uc.Login(context.Background(), "oauth@example.com", "any-password")
			if !errors.Is(err, domain.ErrInvalidCredentials) || resp != nil {
				t.Fatalf("Login = %+v, %v; want ErrInvalidCredentials", resp, err)
			}
			if len(compared) != 1 || string(compared[0]) != string(dummyPasswordHash()) {
				t.Fatalf("compared %d hashes, want one against the dummy", len(compared))
			}
		})
	}
}

// TestAccessToken_CarriesNoPersonalData is the SEC-16 test: login and refresh issue tokens whose
// claims are exactly sub, role, iat and exp - no email, no name.
func TestAccessToken_CarriesNoPersonalData(t *testing.T) {
	hash := mustHash(t, "correct-password")
	repo := sessionFixture(t, "token-a", time.Now().Add(-time.Hour))
	repo.usersByEmail = map[string]*domain.User{
		"user@example.com": {ID: "user-1", Email: "user@example.com", DisplayName: "Max", PasswordHash: hash, EmailVerified: true},
	}
	repo.usersByID["user-1"].DisplayName = "Max"
	uc := NewAuthQueryUseCase(repo, testSigner)

	login, err := uc.Login(context.Background(), "user@example.com", "correct-password")
	if err != nil {
		t.Fatal(err)
	}
	refresh, err := uc.Refresh(context.Background(), "token-a", "session-1")
	if err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{"login": login.Token, "refresh": refresh.Token} {
		claims := jwt.MapClaims{}
		if _, _, err := jwt.NewParser().ParseUnverified(token, claims); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var keys []string
		for key := range claims {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if strings.Join(keys, ",") != "aud,exp,iat,iss,role,sub" {
			t.Fatalf("%s token claims = %v, want exactly aud,exp,iat,iss,role,sub", name, keys)
		}
		for _, value := range claims {
			if s, ok := value.(string); ok && (strings.Contains(s, "@") || s == "Max") {
				t.Fatalf("%s token carries personal data: %v", name, claims)
			}
		}
	}
}
