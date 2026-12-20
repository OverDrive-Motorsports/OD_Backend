/**
##
## OverDrive 2026
## All Technical rights reserved
##
## registration_test.go - Tests of the registration field validation.
##
*/

package domain

import (
	"errors"
	"strings"
	"testing"
)

// assertInvalid fails unless err is a *ValidationError on field.
func assertInvalid(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *ValidationError
	if !errors.As(err, &invalid) || invalid.Field != field {
		t.Fatalf("err = %v, want a ValidationError on %s", err, field)
	}
}

// TestValidateEmail_Normalises proves an accepted email comes back trimmed and lower-cased.
func TestValidateEmail_Normalises(t *testing.T) {
	cases := map[string]string{
		"user@example.com":              "user@example.com",
		"  User.Name+Tag@Example.COM\t": "user.name+tag@example.com",
		"a@b.co":                        "a@b.co",
		"x@sub.domain.example.org":      "x@sub.domain.example.org",
	}
	for input, want := range cases {
		got, err := ValidateEmail(input)
		if err != nil || got != want {
			t.Fatalf("ValidateEmail(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

// TestValidateEmail_RejectsInvalid proves empty, malformed, decorated and oversized addresses
// are refused with a ValidationError on EMAIL.
func TestValidateEmail_RejectsInvalid(t *testing.T) {
	for _, input := range []string{
		"", "   ", "plain", "@example.com", "user@", "user@@example.com", "user@example",
		"user@.example.com", "user@example.com.", "user name@example.com",
		"Name <user@example.com>", "user@example.com (comment)", `"quoted"@example.com`,
		"a@b.com, c@d.com", "user@exa mple.com",
		strings.Repeat("a", EmailMaxBytes-len("@example.com")+1) + "@example.com",
	} {
		_, err := ValidateEmail(input)
		assertInvalid(t, err, FieldEmail)
	}
}

// TestValidatePassword_Bounds proves the 8 to 72 bytes bounds, counted in bytes (a multi-byte
// character counts for its UTF-8 length), and that the password is never trimmed.
func TestValidatePassword_Bounds(t *testing.T) {
	for _, valid := range []string{
		strings.Repeat("a", PasswordMinBytes),
		strings.Repeat("a", PasswordMaxBytes),
		"   pass   ",
		strings.Repeat("é", PasswordMaxBytes/2), // 72 bytes
	} {
		if err := ValidatePassword(valid); err != nil {
			t.Fatalf("ValidatePassword(%d bytes) = %v, want nil", len(valid), err)
		}
	}
	for _, invalid := range []string{
		"",
		strings.Repeat("a", PasswordMinBytes-1),
		strings.Repeat("a", PasswordMaxBytes+1),
		strings.Repeat("é", PasswordMaxBytes/2) + "a", // 73 bytes, 37 characters
	} {
		assertInvalid(t, ValidatePassword(invalid), FieldPassword)
	}
}

// TestValidateUsername proves the username is trimmed, counted in characters (not bytes), and
// refused when empty, longer than 50 characters, or holding control characters or invalid UTF-8.
func TestValidateUsername(t *testing.T) {
	valid := map[string]string{
		"max":                                 "max",
		"  Max Verstappen  ":                  "Max Verstappen",
		strings.Repeat("é", UsernameMaxChars): strings.Repeat("é", UsernameMaxChars),
	}
	for input, want := range valid {
		got, err := ValidateUsername(input)
		if err != nil || got != want {
			t.Fatalf("ValidateUsername(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{
		"", "   ", strings.Repeat("a", UsernameMaxChars+1), "line\nbreak", "nul\x00", "bad\xffutf8",
	} {
		_, err := ValidateUsername(input)
		assertInvalid(t, err, FieldUsername)
	}
}

// TestValidationError_DoesNotEchoInput proves the error text names the field and the rule only.
func TestValidationError_DoesNotEchoInput(t *testing.T) {
	_, err := ValidateEmail("secret-value-not-an-email")
	if strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("error echoes the input: %v", err)
	}
}
