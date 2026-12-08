/**
##
## OverDrive 2026
## All Technical rights reserved
##
## email_verification_usecase_test.go - Tests of the email verification of registrations.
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
)

// recordingMailer is a ports.Mailer keeping what it was asked to send.
type recordingMailer struct {
	sent []domain.Email
	err  error
}

func (m *recordingMailer) Send(_ context.Context, email domain.Email) error {
	m.sent = append(m.sent, email)
	return m.err
}

// withRecordingMailer configures uc's email verification with a recording mailer and links to
// https://api.example.com/v1/auth/verify-email?lang=en, delivers synchronously, and captures the
// background logs.
func withRecordingMailer(uc *AuthQueryUseCase) (*recordingMailer, *[]string) {
	mailer := &recordingMailer{}
	base, _ := url.Parse("https://api.example.com/v1/auth/verify-email?lang=en")
	uc.WithEmailVerification(mailer, base)
	uc.runAsync = func(f func()) { f() }
	logs := &[]string{}
	uc.logf = func(format string, _ ...any) { *logs = append(*logs, format) }
	return mailer, logs
}

// TestRegister_SendsVerificationLink proves a registration stores an unverified account and
// mails the address a link carrying a fresh token, valid 24 hours, on the configured base URL
// (its own parameters kept).
func TestRegister_SendsVerificationLink(t *testing.T) {
	repo := &fakeSessionRepository{}
	uc := NewAuthQueryUseCase(repo, testJWTSecret)
	mailer, _ := withRecordingMailer(uc)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	uc.now = fixedClock(now)

	if _, err := uc.Register(context.Background(), "New@Example.com", "password123", "Max"); err != nil {
		t.Fatal(err)
	}
	if repo.addedUser.EmailVerified {
		t.Fatal("a new password account must start unverified")
	}
	if len(mailer.sent) != 1 || mailer.sent[0].To != "new@example.com" {
		t.Fatalf("sent = %+v, want one email to new@example.com", mailer.sent)
	}
	body := mailer.sent[0].Body
	if !strings.Contains(body, "https://api.example.com/v1/auth/verify-email?lang=en&token=token-1") {
		t.Fatalf("body has no verification link:\n%s", body)
	}
	if !strings.Contains(body, "Hello Max") || !strings.Contains(body, "did not create") {
		t.Fatalf("body misses the greeting or the warning:\n%s", body)
	}
	if v := repo.verifications["token-1"]; v.UserID != "new-user" || !v.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("verification = %+v, want new-user expiring in 24h", v)
	}
}

// TestRegister_SucceedsWhenTheEmailFails proves a failed delivery does not fail the registration
// (the account exists, the user can ask for a resend) and is logged.
func TestRegister_SucceedsWhenTheEmailFails(t *testing.T) {
	uc := NewAuthQueryUseCase(&fakeSessionRepository{}, testJWTSecret)
	mailer, logs := withRecordingMailer(uc)
	mailer.err = errors.New("smtp down")

	if _, err := uc.Register(context.Background(), "new@example.com", "password123", "Max"); err != nil {
		t.Fatalf("Register failed with the email: %v", err)
	}
	if len(*logs) != 1 || !strings.Contains((*logs)[0], "verification email") {
		t.Fatalf("logs = %q, want the delivery failure", *logs)
	}
}

// TestLogin_UnverifiedAccount proves an unverified account cannot log in: with the right
// password it is ErrEmailNotVerified (no session), with a wrong one the usual
// ErrInvalidCredentials, so the state is only revealed to the password's holder.
func TestLogin_UnverifiedAccount(t *testing.T) {
	repo := &fakeSessionRepository{
		usersByEmail: map[string]*domain.User{
			"new@example.com": {ID: "new-user", Email: "new@example.com", PasswordHash: mustHash(t, "password123")},
		},
		addUserSessionErr: errors.New("no session for an unverified account"),
	}
	uc := NewAuthQueryUseCase(repo, testJWTSecret)

	if _, err := uc.Login(context.Background(), "new@example.com", "password123"); !errors.Is(err, domain.ErrEmailNotVerified) {
		t.Fatalf("right password: err = %v, want ErrEmailNotVerified", err)
	}
	if _, err := uc.Login(context.Background(), "new@example.com", "wrong-password"); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatalf("wrong password: err = %v, want ErrInvalidCredentials", err)
	}
}

// TestVerifyEmail proves a live token confirms its account (and is consumed), while an empty,
// unknown, consumed or expired one is ErrInvalidVerificationToken.
func TestVerifyEmail(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	repo := &fakeSessionRepository{verifications: map[string]domain.EmailVerification{
		"live":    {UserID: "user-1", ExpiresAt: now.Add(time.Hour)},
		"expired": {UserID: "user-2", ExpiresAt: now},
	}}
	uc := NewAuthQueryUseCase(repo, testJWTSecret)
	uc.now = fixedClock(now)

	if err := uc.VerifyEmail(context.Background(), "live"); err != nil {
		t.Fatalf("live token: %v", err)
	}
	if len(repo.verifiedUsers) != 1 || repo.verifiedUsers[0] != "user-1" {
		t.Fatalf("verified = %v, want [user-1]", repo.verifiedUsers)
	}
	for _, token := range []string{"live", "", "unknown", "expired"} {
		if err := uc.VerifyEmail(context.Background(), token); !errors.Is(err, domain.ErrInvalidVerificationToken) {
			t.Fatalf("token %q: err = %v, want ErrInvalidVerificationToken", token, err)
		}
	}
	if len(repo.verifiedUsers) != 1 {
		t.Fatalf("an invalid token verified someone: %v", repo.verifiedUsers)
	}

	repo.verificationErr = errors.New("db unavailable")
	if err := uc.VerifyEmail(context.Background(), "any"); !errors.Is(err, repo.verificationErr) {
		t.Fatalf("repository failure: err = %v", err)
	}
}

// TestResendEmailVerification proves a resend mails a new link (replacing the old one) only to
// an unverified password account, and answers nil in every case - unknown address, verified or
// OAuth account, lookup failure - so the answer reveals nothing.
func TestResendEmailVerification(t *testing.T) {
	repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{
		"pending@example.com":  {ID: "pending", Email: "pending@example.com", PasswordHash: "h"},
		"verified@example.com": {ID: "verified", Email: "verified@example.com", PasswordHash: "h", EmailVerified: true},
		"oauth@example.com":    {ID: "oauth", Email: "oauth@example.com", UsesOAuth: true, EmailVerified: true},
	}}
	uc := NewAuthQueryUseCase(repo, testJWTSecret)
	mailer, _ := withRecordingMailer(uc)

	for _, email := range []string{" Pending@Example.com", "pending@example.com", "verified@example.com", "oauth@example.com", "nobody@example.com", "not an email"} {
		if err := uc.ResendEmailVerification(context.Background(), email); err != nil {
			t.Fatalf("%q: err = %v, want nil", email, err)
		}
	}
	if len(mailer.sent) != 2 || mailer.sent[0].To != "pending@example.com" || mailer.sent[1].To != "pending@example.com" {
		t.Fatalf("sent %d emails (%+v), want 2 to pending@example.com", len(mailer.sent), mailer.sent)
	}
	if _, old := repo.verifications["token-1"]; old || len(repo.verifications) != 1 {
		t.Fatalf("verifications = %v, want only the latest", repo.verifications)
	}

	repo.getUserByEmailErr = errors.New("db unavailable")
	if err := uc.ResendEmailVerification(context.Background(), "pending@example.com"); err != nil {
		t.Fatalf("lookup failure surfaced: %v", err)
	}
}

// TestRegister_AbandonedRegistration proves an unverified account whose link has expired gives
// its address back (it is deleted and the address registered anew), while one whose link is
// still valid, a verified account and an OAuth account keep it (ErrEmailAlreadyRegistered).
func TestRegister_AbandonedRegistration(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		user         domain.User
		verification *domain.EmailVerification
		wantReplaced bool
	}{
		"unverified, link expired":    {domain.User{ID: "old", PasswordHash: "h"}, &domain.EmailVerification{UserID: "old", ExpiresAt: now}, true},
		"unverified, no link left":    {domain.User{ID: "old", PasswordHash: "h"}, nil, true},
		"unverified, link still live": {domain.User{ID: "old", PasswordHash: "h"}, &domain.EmailVerification{UserID: "old", ExpiresAt: now.Add(time.Minute)}, false},
		"verified":                    {domain.User{ID: "old", PasswordHash: "h", EmailVerified: true}, nil, false},
		"oauth":                       {domain.User{ID: "old", UsesOAuth: true, EmailVerified: true}, nil, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			user := tc.user
			user.Email = "taken@example.com"
			repo := &fakeSessionRepository{usersByEmail: map[string]*domain.User{"taken@example.com": &user}}
			if tc.verification != nil {
				repo.verifications = map[string]domain.EmailVerification{"old-token": *tc.verification}
			}
			uc := NewAuthQueryUseCase(repo, testJWTSecret)
			withRecordingMailer(uc)
			uc.now = fixedClock(now)

			_, err := uc.Register(context.Background(), "taken@example.com", "password123", "Max")
			if tc.wantReplaced {
				if err != nil || len(repo.deletedUsers) != 1 || repo.addedUser == nil {
					t.Fatalf("err = %v, deleted %v, added %v; want the old account replaced", err, repo.deletedUsers, repo.addedUser)
				}
				return
			}
			if !errors.Is(err, domain.ErrEmailAlreadyRegistered) || len(repo.deletedUsers) != 0 || repo.addedUser != nil {
				t.Fatalf("err = %v, deleted %v; want ErrEmailAlreadyRegistered and nothing touched", err, repo.deletedUsers)
			}
		})
	}
}
