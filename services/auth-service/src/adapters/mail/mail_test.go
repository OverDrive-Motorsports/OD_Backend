/**
##
## OverDrive 2026
## All Technical rights reserved
##
## mail_test.go - Tests of the SMTP and log mailers and of their configuration.
##
*/

package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/core/domain"
)

// fakeSMTPServer accepts one connection and plays a minimal SMTP server (no STARTTLS unless
// offerStartTLS, which is advertised but never completed), recording the commands and the
// message data.
type fakeSMTPServer struct {
	addr     string
	commands chan string
	data     chan string
}

func startFakeSMTPServer(t *testing.T, offerStartTLS bool) *fakeSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &fakeSMTPServer{addr: listener.Addr().String(), commands: make(chan string, 32), data: make(chan string, 1)}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		reader := bufio.NewReader(conn)
		reply := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
		reply("220 fake ESMTP")
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			command := strings.TrimRight(line, "\r\n")
			server.commands <- command
			switch verb := strings.ToUpper(strings.SplitN(command, " ", 2)[0]); verb {
			case "EHLO":
				if offerStartTLS {
					reply("250-fake")
					reply("250 STARTTLS")
				} else {
					reply("250 fake")
				}
			case "MAIL", "RCPT":
				reply("250 OK")
			case "DATA":
				reply("354 go ahead")
				var message strings.Builder
				for {
					dataLine, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					if dataLine == ".\r\n" {
						break
					}
					message.WriteString(dataLine)
				}
				server.data <- message.String()
				reply("250 queued")
			case "QUIT":
				reply("221 bye")
				return
			default:
				reply("502 not implemented")
			}
		}
	}()
	return server
}

func newTestMailer(t *testing.T, addr string, mode TLSMode) *SMTPMailer {
	t.Helper()
	host, port, _ := net.SplitHostPort(addr)
	mailer, err := NewSMTPMailer(SMTPConfig{Host: host, Port: port, From: "OverDrive <no-reply@overdrive.test>", TLS: mode})
	if err != nil {
		t.Fatal(err)
	}
	return mailer
}

// TestSMTPMailer_Delivers proves the full SMTP dialogue (envelope from the sender address,
// recipient, data) and the message: headers, CRLF line endings, dot-stuffing of a line starting
// with a dot, UTF-8 body.
func TestSMTPMailer_Delivers(t *testing.T) {
	server := startFakeSMTPServer(t, false)
	mailer := newTestMailer(t, server.addr, TLSNone)

	err := mailer.Send(context.Background(), domain.Email{
		To: "max@example.com", Subject: "Confirm", Body: "Hello Mäx,\n.hidden line\nhttps://x/verify?token=abc",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	var commands []string
	for len(server.commands) > 0 {
		commands = append(commands, <-server.commands)
	}
	joined := strings.Join(commands, "|")
	if !strings.Contains(joined, "MAIL FROM:<no-reply@overdrive.test>") || !strings.Contains(joined, "RCPT TO:<max@example.com>") {
		t.Fatalf("commands = %q", commands)
	}
	message := <-server.data
	for _, want := range []string{
		"From: \"OverDrive\" <no-reply@overdrive.test>\r\n", "To: max@example.com\r\n", "Subject: Confirm\r\n",
		"Content-Type: text/plain; charset=UTF-8\r\n", "Message-ID: <", "@overdrive.test>\r\n",
		"\r\n\r\nHello Mäx,\r\n..hidden line\r\nhttps://x/verify?token=abc\r\n",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("message misses %q:\n%s", want, message)
		}
	}
}

// TestSMTPMailer_RequiresStartTLS proves the default mode refuses a server that does not offer
// STARTTLS: the link would cross the network in clear text.
func TestSMTPMailer_RequiresStartTLS(t *testing.T) {
	server := startFakeSMTPServer(t, false)
	mailer := newTestMailer(t, server.addr, TLSStartTLS)
	err := mailer.Send(context.Background(), domain.Email{To: "max@example.com", Subject: "s", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, want a STARTTLS refusal", err)
	}
	if len(server.data) != 0 {
		t.Fatal("the message was sent in clear text")
	}
}

// TestSMTPMailer_RefusesHeaderInjection proves a recipient or subject with a line break is
// refused before connecting.
func TestSMTPMailer_RefusesHeaderInjection(t *testing.T) {
	mailer := newTestMailer(t, "127.0.0.1:1", TLSNone)
	for _, email := range []domain.Email{
		{To: "max@example.com\r\nBcc: all@example.com", Subject: "s"},
		{To: "max@example.com", Subject: "s\r\nBcc: all@example.com"},
		{To: "not an address", Subject: "s"},
	} {
		if _, err := mailer.message(email, time.Now()); err == nil {
			t.Fatalf("%+v accepted", email)
		}
	}
}

// TestNewSMTPMailer_Validates proves a missing host, an unknown TLS mode, credentials without
// TLS and a bad sender are refused at startup.
func TestNewSMTPMailer_Validates(t *testing.T) {
	valid := SMTPConfig{Host: "smtp.example.com", Port: "587", From: "no-reply@example.com", TLS: TLSStartTLS}
	for name, mutate := range map[string]func(*SMTPConfig){
		"no host":                   func(c *SMTPConfig) { c.Host = "" },
		"unknown tls mode":          func(c *SMTPConfig) { c.TLS = "ssl" },
		"credentials in clear text": func(c *SMTPConfig) { c.TLS, c.Username = TLSNone, "user" },
		"bad sender":                func(c *SMTPConfig) { c.From = "nobody" },
	} {
		config := valid
		mutate(&config)
		if _, err := NewSMTPMailer(config); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	if _, err := NewSMTPMailer(valid); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
}

// TestLoadMailer proves the environment selects the mailer: none configured is the log mailer
// with a warning; a host needs a sender; defaults are port 587 and STARTTLS.
func TestLoadMailer(t *testing.T) {
	var logs []string
	logf := func(format string, _ ...any) { logs = append(logs, format) }
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}

	mailer, err := LoadMailer(env(nil), logf)
	if _, isLog := mailer.(*LogMailer); err != nil || !isLog || len(logs) != 1 {
		t.Fatalf("no SMTP: %T %v, logs %q; want a LogMailer and a warning", mailer, err, logs)
	}
	if _, err := LoadMailer(env(map[string]string{"AUTH_SMTP_HOST": "smtp.example.com"}), logf); err == nil {
		t.Fatal("a host without AUTH_SMTP_FROM was accepted")
	}
	mailer, err = LoadMailer(env(map[string]string{"AUTH_SMTP_HOST": "smtp.example.com", "AUTH_SMTP_FROM": "no-reply@example.com"}), logf)
	smtpMailer, isSMTP := mailer.(*SMTPMailer)
	if err != nil || !isSMTP || smtpMailer.config.Port != "587" || smtpMailer.config.TLS != TLSStartTLS {
		t.Fatalf("defaults: %+v %v", mailer, err)
	}
}

// TestParseVerificationURL proves only absolute http(s) URLs are accepted as link base.
func TestParseVerificationURL(t *testing.T) {
	for _, valid := range []string{"https://api.example.com/v1/auth/verify-email", "http://localhost:3000/v1/auth/verify-email?x=1"} {
		if _, err := ParseVerificationURL(valid); err != nil {
			t.Fatalf("%q refused: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "/v1/auth/verify-email", "ftp://example.com/x", "https://", "javascript:alert(1)"} {
		if _, err := ParseVerificationURL(invalid); err == nil {
			t.Fatalf("%q accepted", invalid)
		}
	}
}

// TestLogMailer proves the development mailer writes the whole message to the log.
func TestLogMailer(t *testing.T) {
	var got []any
	mailer := NewLogMailer(func(_ string, args ...any) { got = args })
	if err := mailer.Send(context.Background(), domain.Email{To: "a@b.com", Subject: "s", Body: "link"}); err != nil || len(got) != 3 || got[2] != "link" {
		t.Fatalf("logged %v, err %v", got, err)
	}
}
