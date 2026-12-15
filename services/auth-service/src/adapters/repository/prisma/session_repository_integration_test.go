/**
##
## OverDrive 2026
## All Technical rights reserved
##
## session_repository_integration_test.go - Integration tests of the auth repository against Postgres.
##
*/

package prismaadapter

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	db "overdrive/services/auth-service/resources/db"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"overdrive/services/auth-service/src/core/usecases"
	"overdrive/shared/authjwt"
)

// integrationSigner signs the access tokens of the end-to-end tests (a fresh key per run).
var integrationSigner = func() *authjwt.Signer {
	private, _ := authjwt.GenerateKey()
	signer, err := authjwt.NewSigner(private)
	if err != nil {
		panic(err)
	}
	return signer
}()

// integrationClient connects to the database named by INTEGRATION_DATABASE_URL, or skips the
// test when it is unset (plain `go test`). The database name must end with "_test": the tests
// write rows, so a development database is refused, and the database actually reached is
// checked after connecting.
func integrationClient(t *testing.T) *db.PrismaClient {
	t.Helper()
	raw := os.Getenv("INTEGRATION_DATABASE_URL")
	if raw == "" {
		t.Skip("INTEGRATION_DATABASE_URL is not set: run tools/integration-test.sh")
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(strings.TrimPrefix(parsed.Path, "/"), "_test") {
		t.Fatal("INTEGRATION_DATABASE_URL must name a database ending with _test")
	}
	// The schema takes its URL from env(AUTH_DATABASE_URL), which the query engine reads from the
	// environment itself: db.WithDatasourceURL is ignored for such a schema.
	t.Setenv("AUTH_DATABASE_URL", raw)
	client := db.NewClient()
	if err := client.Prisma.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Prisma.Disconnect(); err != nil {
			t.Errorf("disconnect: %v", err)
		}
	})
	var current []struct {
		Name string `json:"name"`
	}
	if err := client.Prisma.QueryRaw(`SELECT current_database()::text AS name`).Exec(context.Background(), &current); err != nil ||
		len(current) != 1 || !strings.HasSuffix(current[0].Name, "_test") {
		t.Fatalf("connected to %v (err %v), want a database ending with _test", current, err)
	}
	return client
}

// uniqueSuffix returns a random hex string, so tests share the database without cleaning it.
func uniqueSuffix(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// addPasswordUser stores a password user, its email verified, and returns it with its plain
// password.
func addPasswordUser(t *testing.T, repo *SessionRepository) (*domain.User, string) {
	t.Helper()
	const password = "integration-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	user, err := repo.AddUser(context.Background(), "it-"+uniqueSuffix(t)+"@example.com", string(hash), "it-user")
	if err != nil {
		t.Fatalf("AddUser: %v", err)
	}
	if err := repo.MarkEmailVerified(context.Background(), user.ID); err != nil {
		t.Fatalf("MarkEmailVerified: %v", err)
	}
	return user, password
}

// TestIntegrationRefreshToken_RotatesStoredHash proves a refresh replaces the stored hash: the
// new token matches it, the old one no longer does and is recorded as rotated, and the expiry,
// set to the absolute lifetime at creation, does not move. Only a hash is stored, never the token.
func TestIntegrationRefreshToken_RotatesStoredHash(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	user, _ := addPasswordUser(t, repo)

	created, err := repo.AddUserSession(ctx, user.ID)
	if err != nil {
		t.Fatalf("AddUserSession: %v", err)
	}
	stored, err := repo.GetSessionByID(ctx, created.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetSessionByID: %v %v", stored, err)
	}
	if stored.RefreshToken == created.RefreshToken {
		t.Fatal("the refresh token is stored in clear")
	}
	if bcrypt.CompareHashAndPassword([]byte(stored.RefreshToken), []byte(created.RefreshToken)) != nil {
		t.Fatal("the stored hash does not match the issued token")
	}

	if wantExpiry := created.CreatedAt.Add(domain.SessionLifetime); created.ExpiresAt.Sub(wantExpiry).Abs() > time.Minute {
		t.Fatalf("expiresAt = %v, want createdAt + SessionLifetime (%v)", created.ExpiresAt, wantExpiry)
	}

	refreshed, err := repo.RefreshToken(ctx, created.ID, created.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	if refreshed.RefreshToken == created.RefreshToken || refreshed.UserID != user.ID {
		t.Fatalf("refreshed = %+v, want a new token for the same user", refreshed)
	}
	stored, err = repo.GetSessionByID(ctx, created.ID)
	if err != nil || stored == nil {
		t.Fatalf("GetSessionByID after refresh: %v %v", stored, err)
	}
	if bcrypt.CompareHashAndPassword([]byte(stored.RefreshToken), []byte(refreshed.RefreshToken)) != nil {
		t.Fatal("the stored hash does not match the new token")
	}
	if bcrypt.CompareHashAndPassword([]byte(stored.RefreshToken), []byte(created.RefreshToken)) == nil {
		t.Fatal("the old token still matches the stored hash")
	}
	if !stored.ExpiresAt.Equal(created.ExpiresAt) || !refreshed.ExpiresAt.Equal(created.ExpiresAt) {
		t.Fatalf("expiry moved: stored %v, returned %v, want %v", stored.ExpiresAt, refreshed.ExpiresAt, created.ExpiresAt)
	}
	if rotated, err := repo.IsRotatedRefreshToken(ctx, created.ID, created.RefreshToken); err != nil || !rotated {
		t.Fatalf("IsRotatedRefreshToken(old) = %v, %v; want true", rotated, err)
	}
	if rotated, err := repo.IsRotatedRefreshToken(ctx, created.ID, refreshed.RefreshToken); err != nil || rotated {
		t.Fatalf("IsRotatedRefreshToken(current) = %v, %v; want false", rotated, err)
	}
	if _, err := repo.RefreshToken(ctx, created.ID, created.RefreshToken); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("second rotation of the same token: err = %v, want ErrRefreshTokenReused", err)
	}
}

// TestIntegrationRefreshToken_ConcurrentRotationOfOneToken proves the rotated-token primary key
// serialises concurrent refreshes with the same token: exactly one rotation succeeds and every
// other one gets ErrRefreshTokenReused.
func TestIntegrationRefreshToken_ConcurrentRotationOfOneToken(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	user, _ := addPasswordUser(t, repo)
	created, err := repo.AddUserSession(ctx, user.ID)
	if err != nil {
		t.Fatalf("AddUserSession: %v", err)
	}
	const attempts = 8

	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.RefreshToken(ctx, created.ID, created.RefreshToken)
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	succeeded := 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, domain.ErrRefreshTokenReused):
			t.Fatalf("losing rotation: err = %v, want ErrRefreshTokenReused", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d rotations succeeded, want exactly 1", succeeded)
	}
}

// TestIntegrationRefresh_ExpiredSessionDeleted proves, on the real repository, that a session
// past its expiresAt is refused with ErrSessionExpired even with its current token, and deleted.
func TestIntegrationRefresh_ExpiredSessionDeleted(t *testing.T) {
	client := integrationClient(t)
	repo := NewSessionRepository(client)
	ctx := context.Background()
	user, password := addPasswordUser(t, repo)
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner)

	login, err := uc.Login(ctx, user.Email, password)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if _, err := client.AuthSession.FindUnique(db.AuthSession.ID.Equals(login.SessionID)).Update(
		db.AuthSession.ExpiresAt.Set(time.Now().Add(-time.Minute)),
	).Exec(ctx); err != nil {
		t.Fatalf("expire the session: %v", err)
	}

	if _, err := uc.Refresh(ctx, login.RefreshToken, login.SessionID); !errors.Is(err, domain.ErrSessionExpired) {
		t.Fatalf("refresh of an expired session: err = %v, want ErrSessionExpired", err)
	}
	if session, err := repo.GetUserSession(ctx, user.ID, login.SessionID); err != nil || session != nil {
		t.Fatalf("expired session = %v, %v; want it deleted", session, err)
	}
}

// TestIntegrationLogout_RevokesSession proves logout with the current refresh token deletes the
// session (it can no longer be refreshed) and that logging out again still succeeds.
func TestIntegrationLogout_RevokesSession(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	user, password := addPasswordUser(t, repo)
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner)

	login, err := uc.Login(ctx, user.Email, password)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if err := uc.Logout(ctx, "not-the-token", login.SessionID); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("logout with a wrong token: err = %v, want ErrInvalidToken", err)
	}
	if err := uc.Logout(ctx, login.RefreshToken, login.SessionID); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := uc.Refresh(ctx, login.RefreshToken, login.SessionID); !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("refresh after logout: err = %v, want ErrInvalidSession", err)
	}
	if err := uc.Logout(ctx, login.RefreshToken, login.SessionID); err != nil {
		t.Fatalf("second Logout: %v", err)
	}
}

// TestIntegrationRefresh_ReusedTokenRevokesSession proves, through the real use case on the
// real repository, that a refresh token works once: presenting the previous token again after a
// refresh is detected as reuse (ErrRefreshTokenReused) and revokes the session, so the new token
// stops working too.
func TestIntegrationRefresh_ReusedTokenRevokesSession(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	user, password := addPasswordUser(t, repo)
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner)

	login, err := uc.Login(ctx, user.Email, password)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	first, err := uc.Refresh(ctx, login.RefreshToken, login.SessionID)
	if err != nil {
		t.Fatalf("first Refresh: %v", err)
	}
	if _, err := uc.Refresh(ctx, "never-issued", login.SessionID); !errors.Is(err, domain.ErrInvalidToken) {
		t.Fatalf("unknown token: err = %v, want ErrInvalidToken", err)
	}
	if _, err := uc.Refresh(ctx, login.RefreshToken, login.SessionID); !errors.Is(err, domain.ErrRefreshTokenReused) {
		t.Fatalf("replayed token: err = %v, want ErrRefreshTokenReused", err)
	}
	if _, err := uc.Refresh(ctx, first.RefreshToken, login.SessionID); !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("Refresh with the rotated-in token after reuse: err = %v, want ErrInvalidSession", err)
	}
}

// TestIntegrationRemoveUserSession_Revocation proves revocation: another user cannot revoke a
// session (ErrSessionNotFound, session kept), the owner can, the revoked session is gone from
// every read and can no longer be refreshed, and a second revocation reports not found.
func TestIntegrationRemoveUserSession_Revocation(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	owner, password := addPasswordUser(t, repo)
	other, _ := addPasswordUser(t, repo)
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner)

	login, err := uc.Login(ctx, owner.Email, password)
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	kept, err := repo.AddUserSession(ctx, owner.ID)
	if err != nil {
		t.Fatalf("AddUserSession: %v", err)
	}

	if err := repo.RemoveUserSession(ctx, other.ID, login.SessionID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("revocation by another user: err = %v, want ErrSessionNotFound", err)
	}
	if session, err := repo.GetUserSession(ctx, owner.ID, login.SessionID); err != nil || session == nil {
		t.Fatalf("session after a foreign revocation = %v, %v; want it kept", session, err)
	}

	if err := repo.RemoveUserSession(ctx, owner.ID, login.SessionID); err != nil {
		t.Fatalf("revocation by the owner: %v", err)
	}
	if session, err := repo.GetUserSession(ctx, owner.ID, login.SessionID); err != nil || session != nil {
		t.Fatalf("revoked session = %v, %v; want nil, nil", session, err)
	}
	sessions, err := repo.GetUserSessions(ctx, owner.ID)
	if err != nil || len(sessions) != 1 || sessions[0].ID != kept.ID {
		t.Fatalf("remaining sessions = %+v (err %v), want only %s", sessions, err, kept.ID)
	}
	if _, err := uc.Refresh(ctx, login.RefreshToken, login.SessionID); !errors.Is(err, domain.ErrInvalidSession) {
		t.Fatalf("refresh of a revoked session: err = %v, want ErrInvalidSession", err)
	}
	if err := repo.RemoveUserSession(ctx, owner.ID, login.SessionID); !errors.Is(err, domain.ErrSessionNotFound) {
		t.Fatalf("second revocation: err = %v, want ErrSessionNotFound", err)
	}
}

// TestIntegrationAddOAuthUser_CreatesUserAndLink proves an OAuth sign-up stores a
// password-less user and its provider link, found back by the provider identity and by email.
func TestIntegrationAddOAuthUser_CreatesUserAndLink(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	suffix := uniqueSuffix(t)
	email, subject := "oauth-"+suffix+"@example.com", "subject-"+suffix

	user, err := repo.AddOAuthUser(ctx, email, "oauth-user", domain.OAuthProviderGoogle, subject)
	if err != nil {
		t.Fatalf("AddOAuthUser: %v", err)
	}
	if !uuidV4Pattern.MatchString(user.ID) || !user.UsesOAuth || user.PasswordHash != "" || user.Role != domain.RoleUser {
		t.Fatalf("user = %+v, want a v4 ID, no password, role user", user)
	}
	linked, err := repo.GetUserByOAuthAccount(ctx, domain.OAuthProviderGoogle, subject)
	if err != nil || linked == nil || linked.ID != user.ID {
		t.Fatalf("GetUserByOAuthAccount = %v, %v; want %s", linked, err, user.ID)
	}
	if other, err := repo.GetUserByOAuthAccount(ctx, domain.OAuthProviderF1TV, subject); err != nil || other != nil {
		t.Fatalf("same subject on another provider = %v, %v; want nil, nil", other, err)
	}
	byEmail, err := repo.GetUserByEmail(ctx, email)
	if err != nil || byEmail == nil || byEmail.ID != user.ID || !byEmail.UsesOAuth {
		t.Fatalf("GetUserByEmail = %+v, %v", byEmail, err)
	}
}

// TestIntegrationAddOAuthUser_IsAtomic proves the user and its link are written in one
// transaction: when the link insert fails (identity already linked), the user inserted just
// before it is rolled back. A second sign-up with a taken email fails too.
func TestIntegrationAddOAuthUser_IsAtomic(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	suffix := uniqueSuffix(t)
	email, subject := "oauth-"+suffix+"@example.com", "subject-"+suffix
	if _, err := repo.AddOAuthUser(ctx, email, "first", domain.OAuthProviderGoogle, subject); err != nil {
		t.Fatalf("AddOAuthUser: %v", err)
	}

	freshEmail := "fresh-" + suffix + "@example.com"
	if _, err := repo.AddOAuthUser(ctx, freshEmail, "second", domain.OAuthProviderGoogle, subject); err == nil {
		t.Fatal("linking an already linked identity must fail")
	}
	if user, err := repo.GetUserByEmail(ctx, freshEmail); err != nil || user != nil {
		t.Fatalf("user left behind by the failed link = %v, %v; want nil, nil", user, err)
	}

	if _, err := repo.AddOAuthUser(ctx, email, "third", domain.OAuthProviderGoogle, "fresh-subject-"+suffix); err == nil {
		t.Fatal("a second user with the same email must fail")
	}
}

// identityProvider is an OAuth provider whose code exchange always yields the same identity,
// standing in for Google in the end-to-end OAuth tests.
type identityProvider struct{ identity domain.OAuthIdentity }

func (p identityProvider) ID() string                     { return "google" }
func (p identityProvider) Name() string                   { return "Google" }
func (p identityProvider) Type() domain.OAuthProviderType { return domain.OAuthProviderGoogle }
func (p identityProvider) AuthCodeURL(state string, challenge string) string {
	return "https://provider.test/auth"
}
func (p identityProvider) ExchangeCode(ctx context.Context, code string, verifier string) (*domain.OAuthIdentity, error) {
	identity := p.identity
	return &identity, nil
}

var _ ports.OAuthProvider = identityProvider{}

// TestIntegrationOAuthRegister_Concurrent proves, end to end on the real repository, that
// registering the same provider identity several times at once (each request with its own
// state) creates one account: exactly one registration succeeds, and every other one gets
// ErrOAuthAccountAlreadyLinked or, when it lost on the email, ErrEmailAlreadyRegistered - both
// answered 409 - never another error (a 500).
func TestIntegrationOAuthRegister_Concurrent(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	suffix := uniqueSuffix(t)
	email, subject := "oauth-race-"+suffix+"@example.com", "subject-race-"+suffix
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner, identityProvider{identity: domain.OAuthIdentity{
		Subject: subject, Email: email, EmailVerified: true, DisplayName: "Racer",
	}})
	const attempts = 8
	callbacks := make([]domain.OAuthCallback, attempts)
	for i := range callbacks {
		auth, err := uc.OAuthAuthorize("google")
		if err != nil {
			t.Fatal(err)
		}
		callbacks[i] = domain.OAuthCallback{Code: "code", State: auth.State, CodeVerifier: auth.CodeVerifier}
	}

	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for _, callback := range callbacks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := uc.OAuthRegister(ctx, "google", callback, "")
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	succeeded := 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, domain.ErrOAuthAccountAlreadyLinked), errors.Is(err, domain.ErrEmailAlreadyRegistered):
		default:
			t.Fatalf("losing registration: err = %v, want a conflict", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d registrations succeeded, want exactly 1", succeeded)
	}
	if user, err := repo.GetUserByOAuthAccount(ctx, domain.OAuthProviderGoogle, subject); err != nil || user == nil || user.Email != email {
		t.Fatalf("linked user = %+v, %v", user, err)
	}
}

// TestIntegrationAddOAuthUser_ConflictErrors proves the repository names the conflict when an
// OAuth registration fails on a unique constraint: the identity already linked, or its email
// already taken by another account.
func TestIntegrationAddOAuthUser_ConflictErrors(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	suffix := uniqueSuffix(t)
	email, subject := "oauth-conflict-"+suffix+"@example.com", "subject-conflict-"+suffix
	if _, err := repo.AddOAuthUser(ctx, email, "first", domain.OAuthProviderGoogle, subject); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AddOAuthUser(ctx, "other-"+suffix+"@example.com", "x", domain.OAuthProviderGoogle, subject); !errors.Is(err, domain.ErrOAuthAccountAlreadyLinked) {
		t.Fatalf("same identity: err = %v, want ErrOAuthAccountAlreadyLinked", err)
	}
	if _, err := repo.AddOAuthUser(ctx, email, "x", domain.OAuthProviderGoogle, "other-"+subject); !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		t.Fatalf("same email: err = %v, want ErrEmailAlreadyRegistered", err)
	}
}

// TestIntegrationConsumeOAuthState proves a state is accepted once, even when presented by
// several requests at once (exactly one succeeds, the others get ErrInvalidOAuthState), and that
// expired rows are deleted while unexpired ones are kept.
func TestIntegrationConsumeOAuthState(t *testing.T) {
	client := integrationClient(t)
	repo := NewSessionRepository(client)
	ctx := context.Background()
	suffix := uniqueSuffix(t)
	expiresAt := time.Now().Add(10 * time.Minute)

	const attempts = 8
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- repo.ConsumeOAuthState(ctx, "state-"+suffix, expiresAt)
		}()
	}
	wg.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		} else if !errors.Is(err, domain.ErrInvalidOAuthState) {
			t.Fatalf("replayed state: err = %v, want ErrInvalidOAuthState", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d uses succeeded, want exactly 1", succeeded)
	}

	if _, err := client.UsedOAuthState.CreateOne(
		db.UsedOAuthState.ID.Set("expired-"+suffix),
		db.UsedOAuthState.ExpiresAt.Set(time.Now().Add(-time.Minute)),
	).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.ConsumeOAuthState(ctx, "next-"+suffix, expiresAt); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"expired-" + suffix: false, "state-" + suffix: true, "next-" + suffix: true} {
		_, err := client.UsedOAuthState.FindUnique(db.UsedOAuthState.ID.Equals(id)).Exec(ctx)
		if found := err == nil; found != want {
			t.Fatalf("row %s kept = %v (err %v), want %v", id, found, err, want)
		}
	}
}

// TestIntegrationAddUser_ConcurrentRegistration proves the email unique constraint holds when
// the same email registers several times at once: exactly one insert succeeds and every other
// one gets domain.ErrEmailAlreadyRegistered (the use case's existence check runs before the
// insert, so this is what a request losing the race receives: a 409, not a 500).
func TestIntegrationAddUser_ConcurrentRegistration(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	email := "race-" + uniqueSuffix(t) + "@example.com"
	const attempts = 8

	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.AddUser(ctx, email, "hash", "racer")
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
			continue
		}
		if !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
			t.Fatalf("losing registration: err = %v, want ErrEmailAlreadyRegistered", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d registrations succeeded, want exactly 1", succeeded)
	}
	if user, err := repo.GetUserByEmail(ctx, email); err != nil || user == nil {
		t.Fatalf("GetUserByEmail = %v, %v", user, err)
	}
}

// TestIntegrationRegister_EmailUniqueCaseInsensitively proves, on the real repository, that an
// account stored with a mixed-case email (before emails were lower-cased) is found by any
// spelling of it: registering it again in another case is ErrEmailAlreadyRegistered, and login
// works with the lower-cased address.
func TestIntegrationRegister_EmailUniqueCaseInsensitively(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner)
	suffix := uniqueSuffix(t)
	const password = "integration-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	legacy, err := repo.AddUser(ctx, "Legacy-"+suffix+"@Example.COM", string(hash), "legacy")
	if err != nil {
		t.Fatalf("AddUser: %v", err)
	}
	if err := repo.MarkEmailVerified(ctx, legacy.ID); err != nil {
		t.Fatalf("MarkEmailVerified: %v", err)
	}

	found, err := repo.GetUserByEmail(ctx, "legacy-"+suffix+"@example.com")
	if err != nil || found == nil || found.ID != legacy.ID {
		t.Fatalf("case-insensitive GetUserByEmail = %v, %v; want %s", found, err, legacy.ID)
	}
	if _, err := uc.Register(ctx, "  LEGACY-"+suffix+"@example.com ", "password123", "copycat"); !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		t.Fatalf("register in another case: err = %v, want ErrEmailAlreadyRegistered", err)
	}
	if _, err := uc.Login(ctx, "legacy-"+suffix+"@example.com", password); err != nil {
		t.Fatalf("login with the lower-cased address: %v", err)
	}

	if _, err := uc.Register(ctx, "  Fresh-"+suffix+"@Example.COM ", "password123", "  fresh  "); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stored, err := repo.GetUserByEmail(ctx, "fresh-"+suffix+"@example.com")
	if err != nil || stored == nil || stored.Email != "fresh-"+suffix+"@example.com" || stored.DisplayName != "fresh" {
		t.Fatalf("stored user = %+v (err %v), want the normalised email and username", stored, err)
	}
}

// channelMailer is a ports.Mailer handing each email to a channel.
type channelMailer chan domain.Email

func (m channelMailer) Send(_ context.Context, email domain.Email) error {
	m <- email
	return nil
}

// TestIntegrationEmailVerification_Flow proves the whole flow on the real repository: a
// registration stores an unverified account (refused at login with ErrEmailNotVerified) and
// mails a link; a resend replaces the link (the first token stops working); the second link
// confirms the account, which can then log in, and cannot be used twice.
func TestIntegrationEmailVerification_Flow(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	mailer := make(channelMailer, 2)
	base, _ := url.Parse("https://api.example.com/v1/auth/verify-email")
	uc := usecases.NewAuthQueryUseCase(repo, integrationSigner).WithEmailVerification(mailer, base)
	email := "verify-" + uniqueSuffix(t) + "@example.com"
	tokenOf := func(message domain.Email) string {
		t.Helper()
		start := strings.Index(message.Body, "token=")
		if start < 0 {
			t.Fatalf("no token in %q", message.Body)
		}
		return strings.Fields(message.Body[start+len("token="):])[0]
	}
	receive := func() domain.Email {
		t.Helper()
		select {
		case message := <-mailer:
			return message
		case <-time.After(10 * time.Second):
			t.Fatal("no email sent")
			return domain.Email{}
		}
	}

	if _, err := uc.Register(ctx, email, "password123", "verifier"); err != nil {
		t.Fatalf("Register: %v", err)
	}
	first := tokenOf(receive())
	if _, err := uc.Login(ctx, email, "password123"); !errors.Is(err, domain.ErrEmailNotVerified) {
		t.Fatalf("login before verification: err = %v, want ErrEmailNotVerified", err)
	}

	if err := uc.ResendEmailVerification(ctx, email); err != nil {
		t.Fatal(err)
	}
	second := tokenOf(receive())
	if err := uc.VerifyEmail(ctx, first); !errors.Is(err, domain.ErrInvalidVerificationToken) {
		t.Fatalf("replaced token: err = %v, want ErrInvalidVerificationToken", err)
	}
	if err := uc.VerifyEmail(ctx, second); err != nil {
		t.Fatalf("VerifyEmail: %v", err)
	}
	if _, err := uc.Login(ctx, email, "password123"); err != nil {
		t.Fatalf("login after verification: %v", err)
	}
	if err := uc.VerifyEmail(ctx, second); !errors.Is(err, domain.ErrInvalidVerificationToken) {
		t.Fatalf("token reused: err = %v, want ErrInvalidVerificationToken", err)
	}
	if _, err := uc.Register(ctx, email, "password123", "copycat"); !errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		t.Fatalf("register over a verified account: err = %v", err)
	}
}

// TestIntegrationEmailVerification_Repository proves the repository pieces: liveness follows
// expiresAt, an unverified account can be deleted but a verified one never is, and OAuth
// accounts are verified from the start.
func TestIntegrationEmailVerification_Repository(t *testing.T) {
	repo := NewSessionRepository(integrationClient(t))
	ctx := context.Background()
	now := time.Now()

	pending, err := repo.AddUser(ctx, "pending-"+uniqueSuffix(t)+"@example.com", "hash", "pending")
	if err != nil || pending.EmailVerified {
		t.Fatalf("AddUser = %+v, %v; want an unverified account", pending, err)
	}
	if _, err := repo.CreateEmailVerification(ctx, pending.ID, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if live, err := repo.HasLiveEmailVerification(ctx, pending.ID, now); err != nil || live {
		t.Fatalf("expired verification counted as live: %v %v", live, err)
	}
	token, err := repo.CreateEmailVerification(ctx, pending.ID, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if live, err := repo.HasLiveEmailVerification(ctx, pending.ID, now); err != nil || !live {
		t.Fatalf("live verification not found: %v %v", live, err)
	}
	if v, err := repo.GetEmailVerification(ctx, token); err != nil || v == nil || v.UserID != pending.ID {
		t.Fatalf("GetEmailVerification = %+v, %v", v, err)
	}
	if v, err := repo.GetEmailVerification(ctx, "unknown"); err != nil || v != nil {
		t.Fatalf("unknown token = %+v, %v", v, err)
	}

	verified, _ := addPasswordUser(t, repo)
	if deleted, err := repo.DeleteUnverifiedUser(ctx, verified.ID); err != nil || deleted {
		t.Fatalf("a verified account was deleted: %v %v", deleted, err)
	}
	if deleted, err := repo.DeleteUnverifiedUser(ctx, pending.ID); err != nil || !deleted {
		t.Fatalf("DeleteUnverifiedUser = %v, %v", deleted, err)
	}
	if v, err := repo.GetEmailVerification(ctx, token); err != nil || v != nil {
		t.Fatalf("verification survived its user: %+v %v", v, err)
	}

	oauth, err := repo.AddOAuthUser(ctx, "oauth-v-"+uniqueSuffix(t)+"@example.com", "o", domain.OAuthProviderGoogle, "sub-"+uniqueSuffix(t))
	if err != nil || !oauth.EmailVerified {
		t.Fatalf("AddOAuthUser = %+v, %v; want a verified account", oauth, err)
	}
}
