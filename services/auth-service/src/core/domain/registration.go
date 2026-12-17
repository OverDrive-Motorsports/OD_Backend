/**
##
## OverDrive 2026
## All Technical rights reserved
##
## registration.go - Validation and normalisation of the credentials given at registration.
##
*/

package domain

import (
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// EmailMaxBytes is the longest address SMTP can carry (RFC 5321 §4.5.3.1.3), under the
	// User.email column's 255 characters.
	EmailMaxBytes = 254
	// PasswordMinBytes is the shortest password accepted at registration.
	PasswordMinBytes = 8
	// PasswordMaxBytes is bcrypt's input limit: bcrypt refuses anything longer, which would
	// otherwise surface as a 500 at hashing time.
	PasswordMaxBytes = 72
	// UsernameMaxChars matches the User.displayName column (VarChar(50), counted in characters).
	UsernameMaxChars = 50
)

// Fields named by a ValidationError. The HTTP layer turns them into INVALID_<FIELD> codes.
const (
	FieldEmail    = "EMAIL"
	FieldPassword = "PASSWORD"
	FieldUsername = "USERNAME"
)

// ValidationError reports a registration field the client must correct. Message is safe to
// show to the client: it never echoes the submitted value.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("invalid %s: %s", strings.ToLower(e.Field), e.Message)
}

// NormalizeEmail returns email trimmed and lower-cased, the form every account is stored and
// looked up under, so two spellings of one address are one account. It does not validate:
// login normalises with it too, and must answer an unknown address like a wrong password.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidateEmail normalises email (see NormalizeEmail) and checks it is a bare address
// (local@domain, no display name or comment), at most EmailMaxBytes long, whose domain has at
// least one dot.
func ValidateEmail(email string) (string, error) {
	normalized := NormalizeEmail(email)
	invalid := func(message string) (string, error) {
		return "", &ValidationError{Field: FieldEmail, Message: message}
	}
	if normalized == "" {
		return invalid("email is required")
	}
	if len(normalized) > EmailMaxBytes {
		return invalid(fmt.Sprintf("email must be at most %d bytes", EmailMaxBytes))
	}
	// ParseAddress also accepts "Name <a@b.c>" and quoted or commented forms: only an input
	// that is exactly the parsed address is kept.
	parsed, err := mail.ParseAddress(normalized)
	if err != nil || parsed.Address != normalized {
		return invalid("email is not a valid address")
	}
	domainPart := normalized[strings.LastIndexByte(normalized, '@')+1:]
	if !strings.Contains(domainPart, ".") || strings.HasPrefix(domainPart, ".") || strings.HasSuffix(domainPart, ".") {
		return invalid("email is not a valid address")
	}
	return normalized, nil
}

// ValidatePassword checks the password is PasswordMinBytes to PasswordMaxBytes long, in bytes
// (bcrypt's unit). It is never trimmed: every character is part of the secret.
func ValidatePassword(password string) error {
	if len(password) < PasswordMinBytes || len(password) > PasswordMaxBytes {
		return &ValidationError{
			Field:   FieldPassword,
			Message: fmt.Sprintf("password must be %d to %d bytes long", PasswordMinBytes, PasswordMaxBytes),
		}
	}
	return nil
}

// ValidateUsername trims username and checks it is valid UTF-8, without control characters
// (line breaks included), and 1 to UsernameMaxChars characters long.
func ValidateUsername(username string) (string, error) {
	trimmed := strings.TrimSpace(username)
	if !utf8.ValidString(trimmed) || strings.IndexFunc(trimmed, unicode.IsControl) >= 0 {
		return "", &ValidationError{Field: FieldUsername, Message: "username contains invalid characters"}
	}
	if count := utf8.RuneCountInString(trimmed); count < 1 || count > UsernameMaxChars {
		return "", &ValidationError{
			Field:   FieldUsername,
			Message: fmt.Sprintf("username must be 1 to %d characters long", UsernameMaxChars),
		}
	}
	return trimmed, nil
}
