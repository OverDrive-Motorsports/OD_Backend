/**
##
## OverDrive 2026
## All Technical rights reserved
##
## smtp.go - Sends emails through an SMTP server.
##
*/

// Package mail implements ports.Mailer: over SMTP, or into the log when no server is configured.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"overdrive/services/auth-service/src/core/domain"
)

// TLSMode is how the connection to the SMTP server is secured.
type TLSMode string

const (
	// TLSStartTLS upgrades a plain connection with STARTTLS, and refuses a server not offering
	// it (submission port 587).
	TLSStartTLS TLSMode = "starttls"
	// TLSImplicit connects over TLS from the start (port 465).
	TLSImplicit TLSMode = "implicit"
	// TLSNone sends in clear text: only for a local mail catcher (e.g. Mailpit) in development,
	// since a verification link is a credential.
	TLSNone TLSMode = "none"
)

// SMTPConfig is the SMTP server and the sender of the emails.
type SMTPConfig struct {
	Host     string
	Port     string
	Username string // empty: no authentication
	Password string
	From     string // the sender address, e.g. "OverDrive <no-reply@example.com>"
	TLS      TLSMode
}

// SMTPMailer sends each email over a new SMTP connection.
type SMTPMailer struct {
	config SMTPConfig
	from   *mail.Address
	dialer net.Dialer
}

// NewSMTPMailer validates config and returns a mailer for it.
func NewSMTPMailer(config SMTPConfig) (*SMTPMailer, error) {
	if config.Host == "" || config.Port == "" {
		return nil, errors.New("smtp: host and port are required")
	}
	switch config.TLS {
	case TLSStartTLS, TLSImplicit, TLSNone:
	default:
		return nil, fmt.Errorf("smtp: unknown TLS mode %q (starttls, implicit or none)", config.TLS)
	}
	if config.Username != "" && config.TLS == TLSNone {
		return nil, errors.New("smtp: refusing to send credentials without TLS")
	}
	from, err := mail.ParseAddress(config.From)
	if err != nil {
		return nil, fmt.Errorf("smtp: invalid sender address %q: %w", config.From, err)
	}
	return &SMTPMailer{config: config, from: from, dialer: net.Dialer{Timeout: 10 * time.Second}}, nil
}

// Send delivers email, within ctx's deadline.
func (m *SMTPMailer) Send(ctx context.Context, email domain.Email) error {
	message, err := m.message(email, time.Now())
	if err != nil {
		return err
	}

	address := net.JoinHostPort(m.config.Host, m.config.Port)
	tlsConfig := &tls.Config{ServerName: m.config.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if m.config.TLS == TLSImplicit {
		conn, err = (&tls.Dialer{NetDialer: &m.dialer, Config: tlsConfig}).DialContext(ctx, "tcp", address)
	} else {
		conn, err = m.dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("smtp: connect: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	client, err := smtp.NewClient(conn, m.config.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp: greeting: %w", err)
	}
	defer client.Close()

	if m.config.TLS == TLSStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp: server does not offer STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("smtp: starttls: %w", err)
		}
	}
	if m.config.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", m.config.Username, m.config.Password, m.config.Host)); err != nil {
			return fmt.Errorf("smtp: auth: %w", err)
		}
	}
	if err := client.Mail(m.from.Address); err != nil {
		return fmt.Errorf("smtp: MAIL FROM: %w", err)
	}
	if err := client.Rcpt(email.To); err != nil {
		return fmt.Errorf("smtp: RCPT TO: %w", err)
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp: DATA: %w", err)
	}
	if _, err := writer.Write(message); err != nil {
		return fmt.Errorf("smtp: write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("smtp: end of data: %w", err)
	}
	return client.Quit()
}

// message renders email as an RFC 5322 plain-text message with CRLF line endings. A recipient
// or subject holding a line break is refused, so no header can be injected.
func (m *SMTPMailer) message(email domain.Email, now time.Time) ([]byte, error) {
	if strings.ContainsAny(email.To, "\r\n") || strings.ContainsAny(email.Subject, "\r\n") {
		return nil, errors.New("smtp: line break in a header value")
	}
	if _, err := mail.ParseAddress(email.To); err != nil {
		return nil, fmt.Errorf("smtp: invalid recipient: %w", err)
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	domainPart := m.from.Address[strings.LastIndexByte(m.from.Address, '@')+1:]

	var buf bytes.Buffer
	for _, header := range [][2]string{
		{"From", m.from.String()},
		{"To", email.To},
		{"Subject", email.Subject},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(id) + "@" + domainPart + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=UTF-8"},
		{"Content-Transfer-Encoding", "8bit"},
	} {
		buf.WriteString(header[0] + ": " + header[1] + "\r\n")
	}
	buf.WriteString("\r\n")
	body := strings.ReplaceAll(strings.ReplaceAll(email.Body, "\r\n", "\n"), "\n", "\r\n")
	buf.WriteString(body)
	if !strings.HasSuffix(body, "\r\n") {
		buf.WriteString("\r\n")
	}
	return buf.Bytes(), nil
}
