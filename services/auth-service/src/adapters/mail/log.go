/**
##
## OverDrive 2026
## All Technical rights reserved
##
## log.go - Development mailer writing emails to the log.
##
*/

package mail

import (
	"context"

	"overdrive/services/auth-service/src/core/domain"
)

// LogMailer writes each email to logf instead of sending it, for local development without an
// SMTP server. The verification links it logs are credentials: never use it in production.
type LogMailer struct {
	logf func(format string, args ...any)
}

// NewLogMailer returns a mailer writing to logf.
func NewLogMailer(logf func(format string, args ...any)) *LogMailer {
	return &LogMailer{logf: logf}
}

// Send logs email.
func (m *LogMailer) Send(_ context.Context, email domain.Email) error {
	m.logf("auth: email not sent (no SMTP server configured) to=%q subject=%q\n%s", email.To, email.Subject, email.Body)
	return nil
}
