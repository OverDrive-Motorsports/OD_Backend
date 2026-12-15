/**
##
## OverDrive 2026
## All Technical rights reserved
##
## throttled_auth.usecase.go - Brute-force protection of login, refresh and logout.
##
*/

package usecases

import (
	"context"
	"errors"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"strconv"
	"time"
)

// ThrottledAuthUseCase wraps an AuthQueryUseCase with brute-force protection on the routes that
// check a secret: Login (password), Refresh and Logout (refresh token). Each attempt counts
// against two limiters: per account (the email, or the session ID) and per client IP (shared by
// the three routes, so spreading guesses over accounts or routes does not help). Past their free
// attempts, a key must wait a delay doubling with each further failure: meanwhile its attempts
// are refused with *domain.TooManyAttemptsError, before any password or token is checked.
//
// A refused attempt says nothing about the account: an unknown email is counted and delayed
// exactly like an existing one. Failures and refusals are logged with the account and IP, never
// with the password or token.
//
// Account creation (Register, OAuthRegister) has its own, stricter per-IP limit, against
// automated sign-ups: there every attempt counts, successes included, since creating accounts
// is what is limited. Every other method passes through unchanged.
type ThrottledAuthUseCase struct {
	ports.AuthQueryUseCase
	accounts      ports.AttemptLimiter
	ips           ports.AttemptLimiter
	registrations ports.AttemptLimiter
	logf          func(format string, args ...any)
}

// NewThrottledAuthUseCase wraps inner. accounts limits per email and per session, ips per client
// IP (read from the context, see domain.ClientIPFrom), registrations the account creations per
// client IP. logf receives the security log lines.
func NewThrottledAuthUseCase(inner ports.AuthQueryUseCase, accounts ports.AttemptLimiter, ips ports.AttemptLimiter, registrations ports.AttemptLimiter, logf func(format string, args ...any)) *ThrottledAuthUseCase {
	return &ThrottledAuthUseCase{AuthQueryUseCase: inner, accounts: accounts, ips: ips, registrations: registrations, logf: logf}
}

// throttleRegistration runs attempt under the per-IP registration limit. The attempt stays
// counted unless it created nothing and revealed nothing: an invalid field
// (*domain.ValidationError) or a server error is given back. A taken email (409) counts: probing
// which addresses have accounts is what a bot would do.
func (u *ThrottledAuthUseCase) throttleRegistration(ctx context.Context, route string, attempt func() error) error {
	ip := domain.ClientIPFrom(ctx)
	ipKey := "ip:" + ip
	if wait := u.registrations.Acquire(ipKey); wait > 0 {
		u.logf("auth: %s throttled ip=%q retry_after=%s", route, ip, wait.Round(time.Second))
		return &domain.TooManyAttemptsError{RetryAfter: wait}
	}

	err := attempt()
	var invalid *domain.ValidationError
	if err != nil && (errors.As(err, &invalid) || !isClientRegistrationErr(err)) {
		u.registrations.Refund(ipKey)
	}
	return err
}

// isClientRegistrationErr reports whether a registration error is the client's doing (a taken
// address or identity, a bad OAuth callback) rather than the server's.
func isClientRegistrationErr(err error) bool {
	for _, clientErr := range []error{
		domain.ErrEmailAlreadyRegistered, domain.ErrOAuthAccountAlreadyLinked, domain.ErrUnknownOAuthProvider,
		domain.ErrInvalidOAuthState, domain.ErrOAuthExchangeFailed, domain.ErrOAuthEmailNotVerified,
	} {
		if errors.Is(err, clientErr) {
			return true
		}
	}
	return false
}

// Register is AuthQueryUseCase.Register under the per-IP registration limit.
func (u *ThrottledAuthUseCase) Register(ctx context.Context, email string, password string, username string) (*domain.RegistrationResponse, error) {
	var response *domain.RegistrationResponse
	err := u.throttleRegistration(ctx, "register", func() error {
		var err error
		response, err = u.AuthQueryUseCase.Register(ctx, email, password, username)
		return err
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// OAuthRegister is AuthQueryUseCase.OAuthRegister under the per-IP registration limit, shared
// with Register.
func (u *ThrottledAuthUseCase) OAuthRegister(ctx context.Context, providerID string, callback domain.OAuthCallback, username string) (*domain.LoginResponse, error) {
	var response *domain.LoginResponse
	err := u.throttleRegistration(ctx, "oauth register", func() error {
		var err error
		response, err = u.AuthQueryUseCase.OAuthRegister(ctx, providerID, callback, username)
		return err
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// outcome is how a checked attempt counts.
type outcome int

const (
	// succeeded: the secret was right. The account is forgiven; the IP gets this attempt back
	// but keeps its other failures (succeeding on one's own account must not clear guesses made
	// on others).
	succeeded outcome = iota
	// failed: the secret was wrong. The attempt stays counted on both keys.
	failed
	// neutral: the attempt failed through no fault of the client (server error, expired
	// session): it is given back on both keys.
	neutral
)

// throttle runs attempt under the limits of accountKey and the context's client IP. route and
// account name the attempt in the log.
func (u *ThrottledAuthUseCase) throttle(ctx context.Context, route string, accountKey string, account string, attempt func() (outcome, error)) error {
	ip := domain.ClientIPFrom(ctx)
	ipKey := "ip:" + ip

	if wait := u.accounts.Acquire(accountKey); wait > 0 {
		return u.refuse(route, account, ip, wait)
	}
	if wait := u.ips.Acquire(ipKey); wait > 0 {
		u.accounts.Refund(accountKey)
		return u.refuse(route, account, ip, wait)
	}

	result, err := attempt()
	switch result {
	case succeeded:
		u.accounts.Reset(accountKey)
		u.ips.Refund(ipKey)
	case failed:
		u.logf("auth: %s failed %s ip=%q reason=%q", route, account, ip, err.Error())
	default:
		u.accounts.Refund(accountKey)
		u.ips.Refund(ipKey)
	}
	return err
}

// refuse logs and returns the refusal of a throttled attempt.
func (u *ThrottledAuthUseCase) refuse(route string, account string, ip string, wait time.Duration) error {
	u.logf("auth: %s throttled %s ip=%q retry_after=%s", route, account, ip, wait.Round(time.Second))
	return &domain.TooManyAttemptsError{RetryAfter: wait}
}

// Login is AuthQueryUseCase.Login, throttled per email and per IP. Only wrong credentials count
// as failures.
func (u *ThrottledAuthUseCase) Login(ctx context.Context, email string, password string) (*domain.LoginResponse, error) {
	normalized := domain.NormalizeEmail(email)
	var response *domain.LoginResponse
	err := u.throttle(ctx, "login", "email:"+normalized, "email="+quote(normalized), func() (outcome, error) {
		var err error
		response, err = u.AuthQueryUseCase.Login(ctx, email, password)
		return classifyCredentialsErr(err, domain.ErrInvalidCredentials), err
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// Refresh is AuthQueryUseCase.Refresh, throttled per session and per IP.
func (u *ThrottledAuthUseCase) Refresh(ctx context.Context, refreshToken string, sessionID string) (*domain.RefreshResponse, error) {
	var response *domain.RefreshResponse
	err := u.throttle(ctx, "refresh", "session:"+sessionID, "session="+quote(sessionID), func() (outcome, error) {
		var err error
		response, err = u.AuthQueryUseCase.Refresh(ctx, refreshToken, sessionID)
		return classifyCredentialsErr(err, refreshTokenFailures...), err
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// Logout is AuthQueryUseCase.Logout, throttled per session and per IP: it checks the refresh
// token as Refresh does, so it would otherwise be a second place to guess one.
func (u *ThrottledAuthUseCase) Logout(ctx context.Context, refreshToken string, sessionID string) error {
	return u.throttle(ctx, "logout", "session:"+sessionID, "session="+quote(sessionID), func() (outcome, error) {
		err := u.AuthQueryUseCase.Logout(ctx, refreshToken, sessionID)
		return classifyCredentialsErr(err, refreshTokenFailures...), err
	})
}

// refreshTokenFailures are the Refresh and Logout errors a token guesser causes: a wrong or
// replayed token, or a session ID that does not exist.
var refreshTokenFailures = []error{domain.ErrInvalidToken, domain.ErrRefreshTokenReused, domain.ErrInvalidSession}

// classifyCredentialsErr returns succeeded for no error, failed for one of failures, and neutral
// for anything else.
func classifyCredentialsErr(err error, failures ...error) outcome {
	if err == nil {
		return succeeded
	}
	for _, failure := range failures {
		if errors.Is(err, failure) {
			return failed
		}
	}
	return neutral
}

// quote formats a client-supplied value for a log line: escaped (no line can be forged) and cut
// to a bounded length.
func quote(value string) string {
	const maxLogged = 128
	if len(value) > maxLogged {
		value = value[:maxLogged] + "..."
	}
	return strconv.Quote(value)
}

// VerifyEmail is AuthQueryUseCase.VerifyEmail under the per-IP limit of login: a wrong token
// counts as a failure (tokens carry 256 random bits, but guessing is still never free).
func (u *ThrottledAuthUseCase) VerifyEmail(ctx context.Context, token string) error {
	ip := domain.ClientIPFrom(ctx)
	ipKey := "ip:" + ip
	if wait := u.ips.Acquire(ipKey); wait > 0 {
		u.logf("auth: verify email throttled ip=%q retry_after=%s", ip, wait.Round(time.Second))
		return &domain.TooManyAttemptsError{RetryAfter: wait}
	}
	err := u.AuthQueryUseCase.VerifyEmail(ctx, token)
	if errors.Is(err, domain.ErrInvalidVerificationToken) {
		u.logf("auth: verify email failed ip=%q reason=%q", ip, err.Error())
		return err
	}
	u.ips.Refund(ipKey)
	return err
}

// ResendEmailVerification is AuthQueryUseCase.ResendEmailVerification under the registration
// limit, per IP and per address: every request may send an email, so every request counts, which
// also keeps the endpoint from being used to flood someone's inbox.
func (u *ThrottledAuthUseCase) ResendEmailVerification(ctx context.Context, email string) error {
	ip := domain.ClientIPFrom(ctx)
	ipKey, emailKey := "ip:"+ip, "resend:"+domain.NormalizeEmail(email)
	wait := u.registrations.Acquire(ipKey)
	if wait == 0 {
		if wait = u.registrations.Acquire(emailKey); wait > 0 {
			u.registrations.Refund(ipKey)
		}
	}
	if wait > 0 {
		u.logf("auth: verification resend throttled email=%s ip=%q retry_after=%s", quote(domain.NormalizeEmail(email)), ip, wait.Round(time.Second))
		return &domain.TooManyAttemptsError{RetryAfter: wait}
	}
	return u.AuthQueryUseCase.ResendEmailVerification(ctx, email)
}
