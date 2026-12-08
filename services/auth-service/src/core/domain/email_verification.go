/**
##
## OverDrive 2026
## All Technical rights reserved
##
## email_verification.go - Email confirmation of password registrations.
##
*/

package domain

import (
	"errors"
	"time"
)

// EmailVerificationLifetime is how long a verification link stays valid. Past it, the user asks
// for a new one, or the address can be registered again (see AuthQueryUseCase.Register).
const EmailVerificationLifetime = 24 * time.Hour

// ErrEmailNotVerified is returned by Login when the password is right but the account's email
// has not been confirmed yet. It is only ever returned after a password match, so it reveals
// nothing to someone who does not know the password.
var ErrEmailNotVerified = errors.New("email not verified")

// ErrInvalidVerificationToken is returned by VerifyEmail for a token that is unknown, already
// used, replaced by a newer one, or expired.
var ErrInvalidVerificationToken = errors.New("invalid or expired verification token")

// EmailVerification is a pending confirmation of UserID's email.
type EmailVerification struct {
	UserID    string
	ExpiresAt time.Time
}

// RegistrationResponse answers a password registration: the account exists but cannot log in
// before its email is confirmed through the link just sent.
type RegistrationResponse struct {
	EmailVerificationRequired bool `json:"emailVerificationRequired"`
}

// Email is a plain-text message to one recipient.
type Email struct {
	To      string
	Subject string
	Body    string
}
