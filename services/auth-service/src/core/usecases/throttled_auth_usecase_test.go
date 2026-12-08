/**
##
## OverDrive 2026
## All Technical rights reserved
##
## throttled_auth_usecase_test.go - Tests of the brute-force protection of login, refresh, logout.
##
*/

package usecases

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
)

// recordingLimiter is a ports.AttemptLimiter that refuses the keys in locked and records every
// call as "<op> <key>".
type recordingLimiter struct {
	locked map[string]time.Duration
	calls  []string
}

func (l *recordingLimiter) Acquire(key string) time.Duration {
	l.calls = append(l.calls, "acquire "+key)
	return l.locked[key]
}
func (l *recordingLimiter) Refund(key string) { l.calls = append(l.calls, "refund "+key) }
func (l *recordingLimiter) Reset(key string)  { l.calls = append(l.calls, "reset "+key) }

// scriptedAuthUseCase is a ports.AuthQueryUseCase whose Login, Refresh and Logout return err and
// count their calls.
type scriptedAuthUseCase struct {
	ports.AuthQueryUseCase
	err   error
	calls int
}

func (s *scriptedAuthUseCase) Login(context.Context, string, string) (*domain.LoginResponse, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &domain.LoginResponse{Token: "t"}, nil
}

func (s *scriptedAuthUseCase) Refresh(context.Context, string, string) (*domain.RefreshResponse, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &domain.RefreshResponse{Token: "t"}, nil
}

func (s *scriptedAuthUseCase) Logout(context.Context, string, string) error {
	s.calls++
	return s.err
}

func (s *scriptedAuthUseCase) Register(context.Context, string, string, string) (*domain.RegistrationResponse, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &domain.RegistrationResponse{EmailVerificationRequired: true}, nil
}

func (s *scriptedAuthUseCase) VerifyEmail(context.Context, string) error {
	s.calls++
	return s.err
}

func (s *scriptedAuthUseCase) ResendEmailVerification(context.Context, string) error {
	s.calls++
	return s.err
}

func (s *scriptedAuthUseCase) OAuthRegister(context.Context, string, domain.OAuthCallback, string) (*domain.LoginResponse, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &domain.LoginResponse{Token: "t"}, nil
}

// throttledFixture wires a ThrottledAuthUseCase over inner with recording limiters and a log
// capture, and a request context from 203.0.113.7.
type throttledFixture struct {
	uc            *ThrottledAuthUseCase
	inner         *scriptedAuthUseCase
	accounts      *recordingLimiter
	ips           *recordingLimiter
	registrations *recordingLimiter
	logs          []string
	ctx           context.Context
}

func newThrottledFixture(innerErr error) *throttledFixture {
	f := &throttledFixture{
		inner:    &scriptedAuthUseCase{err: innerErr},
		accounts: &recordingLimiter{},
		ips:      &recordingLimiter{},
		ctx:      domain.WithClientIP(context.Background(), "203.0.113.7"),
	}
	f.registrations = &recordingLimiter{}
	f.uc = NewThrottledAuthUseCase(f.inner, f.accounts, f.ips, f.registrations, func(format string, args ...any) {
		f.logs = append(f.logs, fmt.Sprintf(format, args...))
	})
	return f
}

func assertCalls(t *testing.T, name string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%s calls = %q, want %q", name, got, want)
	}
}

// TestThrottledLogin_Outcomes proves how each login outcome counts: a success forgives the
// account and gives the IP its attempt back; wrong credentials stay counted on both and are
// logged with the email and IP but never the password; a server error is given back on both.
func TestThrottledLogin_Outcomes(t *testing.T) {
	const password = "hunter2-secret-password"

	t.Run("success", func(t *testing.T) {
		f := newThrottledFixture(nil)
		if _, err := f.uc.Login(f.ctx, " User@Example.com", password); err != nil {
			t.Fatal(err)
		}
		assertCalls(t, "accounts", f.accounts.calls, "acquire email:user@example.com", "reset email:user@example.com")
		assertCalls(t, "ips", f.ips.calls, "acquire ip:203.0.113.7", "refund ip:203.0.113.7")
		if len(f.logs) != 0 {
			t.Fatalf("a success was logged: %q", f.logs)
		}
	})

	t.Run("wrong credentials", func(t *testing.T) {
		f := newThrottledFixture(domain.ErrInvalidCredentials)
		if _, err := f.uc.Login(f.ctx, "user@example.com", password); !errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("err = %v", err)
		}
		assertCalls(t, "accounts", f.accounts.calls, "acquire email:user@example.com")
		assertCalls(t, "ips", f.ips.calls, "acquire ip:203.0.113.7")
		if len(f.logs) != 1 || !strings.Contains(f.logs[0], `login failed email="user@example.com" ip="203.0.113.7"`) {
			t.Fatalf("logs = %q, want one failure line with the email and IP", f.logs)
		}
		if strings.Contains(f.logs[0], password) {
			t.Fatalf("the password was logged: %q", f.logs[0])
		}
	})

	t.Run("server error", func(t *testing.T) {
		f := newThrottledFixture(errors.New("db unavailable"))
		if _, err := f.uc.Login(f.ctx, "user@example.com", password); err == nil {
			t.Fatal("expected the error")
		}
		assertCalls(t, "accounts", f.accounts.calls, "acquire email:user@example.com", "refund email:user@example.com")
		assertCalls(t, "ips", f.ips.calls, "acquire ip:203.0.113.7", "refund ip:203.0.113.7")
	})
}

// TestThrottledLogin_Refusals proves a delayed account or IP is refused with
// TooManyAttemptsError before the password is checked (the inner login never runs), the
// refusal is logged, and an IP refusal gives back the account attempt just counted.
func TestThrottledLogin_Refusals(t *testing.T) {
	t.Run("account delayed", func(t *testing.T) {
		f := newThrottledFixture(nil)
		f.accounts.locked = map[string]time.Duration{"email:user@example.com": 4 * time.Second}

		_, err := f.uc.Login(f.ctx, "user@example.com", "password")
		var throttled *domain.TooManyAttemptsError
		if !errors.As(err, &throttled) || throttled.RetryAfter != 4*time.Second {
			t.Fatalf("err = %v, want TooManyAttemptsError(4s)", err)
		}
		if f.inner.calls != 0 {
			t.Fatal("the password was checked despite the delay")
		}
		assertCalls(t, "ips", f.ips.calls)
		if len(f.logs) != 1 || !strings.Contains(f.logs[0], "login throttled") {
			t.Fatalf("logs = %q, want one throttled line", f.logs)
		}
	})

	t.Run("ip delayed", func(t *testing.T) {
		f := newThrottledFixture(nil)
		f.ips.locked = map[string]time.Duration{"ip:203.0.113.7": time.Minute}

		_, err := f.uc.Login(f.ctx, "user@example.com", "password")
		var throttled *domain.TooManyAttemptsError
		if !errors.As(err, &throttled) || throttled.RetryAfter != time.Minute || f.inner.calls != 0 {
			t.Fatalf("err = %v, inner calls %d; want TooManyAttemptsError(1m) and no check", err, f.inner.calls)
		}
		assertCalls(t, "accounts", f.accounts.calls, "acquire email:user@example.com", "refund email:user@example.com")
	})
}

// TestThrottledRefreshAndLogout proves refresh and logout count per session and per IP, with a
// wrong, replayed or unknown-session token as failures (logged without the token) and an expired
// session as neutral; a successful logout forgives the session.
func TestThrottledRefreshAndLogout(t *testing.T) {
	const token = "refresh-token-secret-value"
	routes := map[string]func(*throttledFixture) error{
		"refresh": func(f *throttledFixture) error { _, err := f.uc.Refresh(f.ctx, token, "s1"); return err },
		"logout":  func(f *throttledFixture) error { return f.uc.Logout(f.ctx, token, "s1") },
	}
	for route, call := range routes {
		for _, failure := range []error{domain.ErrInvalidToken, domain.ErrRefreshTokenReused, domain.ErrInvalidSession} {
			t.Run(route+" "+failure.Error(), func(t *testing.T) {
				f := newThrottledFixture(failure)
				if err := call(f); !errors.Is(err, failure) {
					t.Fatalf("err = %v", err)
				}
				assertCalls(t, "accounts", f.accounts.calls, "acquire session:s1")
				assertCalls(t, "ips", f.ips.calls, "acquire ip:203.0.113.7")
				if len(f.logs) != 1 || !strings.Contains(f.logs[0], route+` failed session="s1"`) || strings.Contains(f.logs[0], token) {
					t.Fatalf("logs = %q, want one failure line without the token", f.logs)
				}
			})
		}
		t.Run(route+" expired session", func(t *testing.T) {
			f := newThrottledFixture(domain.ErrSessionExpired)
			_ = call(f)
			assertCalls(t, "accounts", f.accounts.calls, "acquire session:s1", "refund session:s1")
			assertCalls(t, "ips", f.ips.calls, "acquire ip:203.0.113.7", "refund ip:203.0.113.7")
		})
		t.Run(route+" success", func(t *testing.T) {
			f := newThrottledFixture(nil)
			if err := call(f); err != nil {
				t.Fatal(err)
			}
			assertCalls(t, "accounts", f.accounts.calls, "acquire session:s1", "reset session:s1")
		})
		t.Run(route+" delayed", func(t *testing.T) {
			f := newThrottledFixture(nil)
			f.ips.locked = map[string]time.Duration{"ip:203.0.113.7": time.Second}
			var throttled *domain.TooManyAttemptsError
			if err := call(f); !errors.As(err, &throttled) || f.inner.calls != 0 {
				t.Fatalf("err = %v, inner calls %d; want TooManyAttemptsError and no check", err, f.inner.calls)
			}
		})
	}
}

// TestThrottled_LogLinesCannotBeForged proves a client-supplied email or session ID is escaped
// and bounded in the log: no line break gets through, and a huge value is cut.
func TestThrottled_LogLinesCannotBeForged(t *testing.T) {
	f := newThrottledFixture(domain.ErrInvalidCredentials)
	_, _ = f.uc.Login(f.ctx, "evil@example.com\nauth: login succeeded email=\"admin\""+strings.Repeat("x", 10_000), "pw")
	_, _ = f.uc.Refresh(f.ctx, "t", "s\r\nforged")

	for _, line := range f.logs {
		if strings.ContainsAny(line, "\r\n") || len(line) > 400 {
			t.Fatalf("unsafe log line (%d bytes): %q", len(line), line)
		}
	}
}

// TestThrottledRegistration is the SEC-21 limit test: password and OAuth registrations share a
// per-IP limit, separate from the login one, where a success or a taken email stays counted
// while an invalid field or a server error is given back; a delayed IP is refused before any
// account is created.
func TestThrottledRegistration(t *testing.T) {
	routes := map[string]func(*throttledFixture) error{
		"register": func(f *throttledFixture) error {
			_, err := f.uc.Register(f.ctx, "new@example.com", "password123", "max")
			return err
		},
		"oauth register": func(f *throttledFixture) error {
			_, err := f.uc.OAuthRegister(f.ctx, "google", domain.OAuthCallback{}, "max")
			return err
		},
	}
	kept := []string{"acquire ip:203.0.113.7"}
	given := []string{"acquire ip:203.0.113.7", "refund ip:203.0.113.7"}
	for route, call := range routes {
		for name, tc := range map[string]struct {
			err  error
			want []string
		}{
			"success":        {nil, kept},
			"email taken":    {domain.ErrEmailAlreadyRegistered, kept},
			"identity taken": {domain.ErrOAuthAccountAlreadyLinked, kept},
			"bad state":      {domain.ErrInvalidOAuthState, kept},
			"invalid field":  {&domain.ValidationError{Field: domain.FieldEmail, Message: "m"}, given},
			"server error":   {errors.New("db unavailable"), given},
		} {
			t.Run(route+" "+name, func(t *testing.T) {
				f := newThrottledFixture(tc.err)
				_ = call(f)
				assertCalls(t, "registrations", f.registrations.calls, tc.want...)
				assertCalls(t, "login ips", f.ips.calls)
				assertCalls(t, "accounts", f.accounts.calls)
			})
		}
		t.Run(route+" delayed", func(t *testing.T) {
			f := newThrottledFixture(nil)
			f.registrations.locked = map[string]time.Duration{"ip:203.0.113.7": 10 * time.Minute}
			var throttled *domain.TooManyAttemptsError
			if err := call(f); !errors.As(err, &throttled) || throttled.RetryAfter != 10*time.Minute || f.inner.calls != 0 {
				t.Fatalf("err = %v, inner calls %d; want TooManyAttemptsError(10m) and no account created", err, f.inner.calls)
			}
			if len(f.logs) != 1 || !strings.Contains(f.logs[0], route+" throttled") {
				t.Fatalf("logs = %q", f.logs)
			}
		})
	}
}

// TestThrottledVerifyEmail proves verification attempts go through the per-IP limit of login: a
// wrong token stays counted (and logged), anything else is given back, and a delayed IP is
// refused before the token is looked up.
func TestThrottledVerifyEmail(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want []string
	}{
		"valid token":   {nil, []string{"acquire ip:203.0.113.7", "refund ip:203.0.113.7"}},
		"invalid token": {domain.ErrInvalidVerificationToken, []string{"acquire ip:203.0.113.7"}},
		"server error":  {errors.New("db unavailable"), []string{"acquire ip:203.0.113.7", "refund ip:203.0.113.7"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newThrottledFixture(tc.err)
			if err := f.uc.VerifyEmail(f.ctx, "tok"); !errors.Is(err, tc.err) && !(err == nil && tc.err == nil) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			assertCalls(t, "ips", f.ips.calls, tc.want...)
			assertCalls(t, "registrations", f.registrations.calls)
		})
	}
	f := newThrottledFixture(nil)
	f.ips.locked = map[string]time.Duration{"ip:203.0.113.7": time.Second}
	var throttled *domain.TooManyAttemptsError
	if err := f.uc.VerifyEmail(f.ctx, "tok"); !errors.As(err, &throttled) || f.inner.calls != 0 {
		t.Fatalf("delayed: err = %v, inner calls %d", err, f.inner.calls)
	}
}

// TestThrottledResendEmailVerification proves every resend counts against the registration
// limit, per IP and per address (so an inbox cannot be flooded from many IPs either), and that a
// delayed key is refused before anything is sent, giving back what was counted.
func TestThrottledResendEmailVerification(t *testing.T) {
	f := newThrottledFixture(nil)
	if err := f.uc.ResendEmailVerification(f.ctx, " Victim@Example.com"); err != nil {
		t.Fatal(err)
	}
	assertCalls(t, "registrations", f.registrations.calls, "acquire ip:203.0.113.7", "acquire resend:victim@example.com")

	f = newThrottledFixture(nil)
	f.registrations.locked = map[string]time.Duration{"resend:victim@example.com": time.Hour}
	var throttled *domain.TooManyAttemptsError
	if err := f.uc.ResendEmailVerification(f.ctx, "victim@example.com"); !errors.As(err, &throttled) || f.inner.calls != 0 {
		t.Fatalf("address delayed: err = %v, inner calls %d", err, f.inner.calls)
	}
	assertCalls(t, "registrations", f.registrations.calls, "acquire ip:203.0.113.7", "acquire resend:victim@example.com", "refund ip:203.0.113.7")

	f = newThrottledFixture(nil)
	f.registrations.locked = map[string]time.Duration{"ip:203.0.113.7": time.Hour}
	if err := f.uc.ResendEmailVerification(f.ctx, "victim@example.com"); !errors.As(err, &throttled) || f.inner.calls != 0 {
		t.Fatalf("ip delayed: err = %v", err)
	}
	assertCalls(t, "registrations", f.registrations.calls, "acquire ip:203.0.113.7")
}
