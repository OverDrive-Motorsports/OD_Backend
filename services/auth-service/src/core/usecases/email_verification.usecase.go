/**
##
## OverDrive 2026
## All Technical rights reserved
##
## email_verification.usecase.go - Email confirmation of password registrations.
##
*/

package usecases

import (
	"context"
	"fmt"
	"net/url"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"strings"
	"time"
)

// emailDeliveryTimeout bounds a background verification delivery (token creation and sending).
const emailDeliveryTimeout = 30 * time.Second

// WithEmailVerification sets how verification links are sent: by mailer, as verificationURL
// with the token added as the `token` query parameter. It returns u.
func (u *AuthQueryUseCase) WithEmailVerification(mailer ports.Mailer, verificationURL *url.URL) *AuthQueryUseCase {
	u.mailer = mailer
	u.verificationURL = verificationURL
	return u
}

// VerifyEmail confirms the email of the account token was sent to. An unknown, used, replaced
// or expired token is ErrInvalidVerificationToken.
func (u *AuthQueryUseCase) VerifyEmail(ctx context.Context, token string) error {
	if token == "" {
		return domain.ErrInvalidVerificationToken
	}
	verification, err := u.repository.GetEmailVerification(ctx, token)
	if err != nil {
		return err
	}
	if verification == nil || !u.now().Before(verification.ExpiresAt) {
		return domain.ErrInvalidVerificationToken
	}
	return u.repository.MarkEmailVerified(ctx, verification.UserID)
}

// ResendEmailVerification sends a new verification link to email when it belongs to a password
// account not verified yet, replacing the previous link. It always returns nil, at once: the
// lookup and the sending run in the background, so neither the answer nor its timing tells
// whether the address has an account.
func (u *AuthQueryUseCase) ResendEmailVerification(ctx context.Context, email string) error {
	email = domain.NormalizeEmail(email)
	ctx = context.WithoutCancel(ctx)
	u.runAsync(func() {
		ctx, cancel := context.WithTimeout(ctx, emailDeliveryTimeout)
		defer cancel()
		user, err := u.repository.GetUserByEmail(ctx, email)
		if err != nil {
			u.logf("auth: verification resend lookup failed: %v", err)
			return
		}
		if user == nil || user.EmailVerified || user.UsesOAuth {
			return
		}
		if err := u.sendVerification(ctx, user); err != nil {
			u.logf("auth: verification resend to user %s failed: %v", user.ID, err)
		}
	})
	return nil
}

// releaseAbandonedRegistration lets Register reuse existing's address when it is a password
// account never verified whose last link has expired: the account is deleted. Otherwise it
// returns ErrEmailAlreadyRegistered.
func (u *AuthQueryUseCase) releaseAbandonedRegistration(ctx context.Context, existing *domain.User) error {
	if existing.EmailVerified || existing.UsesOAuth {
		return domain.ErrEmailAlreadyRegistered
	}
	live, err := u.repository.HasLiveEmailVerification(ctx, existing.ID, u.now())
	if err != nil {
		return err
	}
	if live {
		return domain.ErrEmailAlreadyRegistered
	}
	// Conditional on the account still being unverified: verified meanwhile, it stays.
	deleted, err := u.repository.DeleteUnverifiedUser(ctx, existing.ID)
	if err != nil {
		return err
	}
	if !deleted {
		return domain.ErrEmailAlreadyRegistered
	}
	return nil
}

// sendVerificationAsync sends user's verification link in the background: the registration is
// done whatever happens to the email, and a failure is logged (the user can ask for a resend).
func (u *AuthQueryUseCase) sendVerificationAsync(ctx context.Context, user *domain.User) {
	ctx = context.WithoutCancel(ctx)
	u.runAsync(func() {
		ctx, cancel := context.WithTimeout(ctx, emailDeliveryTimeout)
		defer cancel()
		if err := u.sendVerification(ctx, user); err != nil {
			u.logf("auth: verification email to user %s failed: %v", user.ID, err)
		}
	})
}

// sendVerification creates a new verification for user (replacing any previous one) and mails
// its link.
func (u *AuthQueryUseCase) sendVerification(ctx context.Context, user *domain.User) error {
	if u.mailer == nil || u.verificationURL == nil {
		return fmt.Errorf("email verification is not configured")
	}
	token, err := u.repository.CreateEmailVerification(ctx, user.ID, u.now().Add(domain.EmailVerificationLifetime))
	if err != nil {
		return err
	}
	return u.mailer.Send(ctx, verificationEmail(user, u.verificationLink(token)))
}

// verificationLink returns verificationURL with token as its `token` query parameter (other
// parameters kept).
func (u *AuthQueryUseCase) verificationLink(token string) string {
	link := *u.verificationURL
	query := link.Query()
	query.Set("token", token)
	link.RawQuery = query.Encode()
	return link.String()
}

// verificationEmail is the message carrying link. It says what to do if the user did not
// register: someone may have used their address.
func verificationEmail(user *domain.User, link string) domain.Email {
	body := strings.Join([]string{
		"Hello " + user.DisplayName + ",",
		"",
		"Confirm the email address of your OverDrive account by opening this link:",
		"",
		link,
		"",
		fmt.Sprintf("The link is valid for %d hours. Until then, you cannot sign in.", int(domain.EmailVerificationLifetime.Hours())),
		"",
		"If you did not create an OverDrive account, ignore this email: do not open the link,",
		"and the registration will expire on its own.",
	}, "\n")
	return domain.Email{To: user.Email, Subject: "Confirm your OverDrive email address", Body: body}
}
