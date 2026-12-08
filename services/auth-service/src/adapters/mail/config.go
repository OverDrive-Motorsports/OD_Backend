/**
##
## OverDrive 2026
## All Technical rights reserved
##
## config.go - Email configuration read from the environment.
##
*/

package mail

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"overdrive/services/auth-service/src/core/ports"
)

// LoadMailer returns the mailer the environment describes: an SMTPMailer when AUTH_SMTP_HOST is
// set (AUTH_SMTP_PORT default 587, AUTH_SMTP_USERNAME, AUTH_SMTP_PASSWORD, AUTH_SMTP_FROM
// required, AUTH_SMTP_TLS starttls|implicit|none default starttls), otherwise a LogMailer
// writing to logf, with a warning.
func LoadMailer(getenv func(string) string, logf func(format string, args ...any)) (ports.Mailer, error) {
	host := strings.TrimSpace(getenv("AUTH_SMTP_HOST"))
	if host == "" {
		logf("AUTH_SMTP_HOST is empty: emails are written to this log instead of being sent (development only: the verification links in it are credentials)")
		return NewLogMailer(logf), nil
	}
	config := SMTPConfig{
		Host:     host,
		Port:     strings.TrimSpace(getenv("AUTH_SMTP_PORT")),
		Username: getenv("AUTH_SMTP_USERNAME"),
		Password: getenv("AUTH_SMTP_PASSWORD"),
		From:     strings.TrimSpace(getenv("AUTH_SMTP_FROM")),
		TLS:      TLSMode(strings.ToLower(strings.TrimSpace(getenv("AUTH_SMTP_TLS")))),
	}
	if config.Port == "" {
		config.Port = "587"
	}
	if config.TLS == "" {
		config.TLS = TLSStartTLS
	}
	if config.From == "" {
		return nil, errors.New("AUTH_SMTP_FROM is required when AUTH_SMTP_HOST is set")
	}
	mailer, err := NewSMTPMailer(config)
	if err != nil {
		return nil, fmt.Errorf("AUTH_SMTP_*: %w", err)
	}
	return mailer, nil
}

// ParseVerificationURL parses AUTH_EMAIL_VERIFICATION_URL, the base of the links in verification
// emails (the token is added as a query parameter): an absolute http or https URL, typically the
// public address of GET /v1/auth/verify-email.
func ParseVerificationURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return nil, fmt.Errorf("AUTH_EMAIL_VERIFICATION_URL must be an absolute http(s) URL, got %q", raw)
	}
	return parsed, nil
}
