/**
##
## OverDrive 2026
## All Technical rights reserved
##
## email_verification.controller.go - HTTP handlers confirming the email of a registration.
##
*/

package httpadapter

import (
	"errors"
	"html/template"
	"net/http"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/shared/apierror"
)

// codeEmailNotVerified answers a login with the right password on an unconfirmed account.
const codeEmailNotVerified apierror.Code = "EMAIL_NOT_VERIFIED"

type verifyEmailBody struct {
	Token string `json:"token"`
}

// VerifyEmail confirms an email from a token posted by a client (an app handling the link
// itself): 204, or 400 INVALID_VERIFICATION_TOKEN.
func (c *AuthController) VerifyEmail(w http.ResponseWriter, r *http.Request) {
	var body verifyEmailBody
	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}
	if err := c.usecase.VerifyEmail(r.Context(), body.Token); err != nil {
		writeThrottledErr(w, r, err, classifyVerifyErr)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// verificationPage is the page a verification link opens in the user's browser: the clients are
// native apps, so there is no web frontend to land on. Static text only, no script or style (the
// service's CSP is default-src 'none').
var verificationPage = template.Must(template.New("verification").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>{{.Title}} - OverDrive</title></head>
<body>
<h1>{{.Title}}</h1>
<p>{{.Message}}</p>
</body>
</html>
`))

// VerifyEmailLink confirms an email from the link of the verification email (GET
// ?token=...), and answers a short HTML page, since a person opened it in a browser.
func (c *AuthController) VerifyEmailLink(w http.ResponseWriter, r *http.Request) {
	err := c.usecase.VerifyEmail(r.Context(), r.URL.Query().Get("token"))

	status, page := http.StatusOK, struct{ Title, Message string }{
		"Email address confirmed", "Your email address is confirmed. You can go back to the OverDrive app and sign in.",
	}
	var throttled *domain.TooManyAttemptsError
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrInvalidVerificationToken):
		status, page.Title, page.Message = http.StatusBadRequest, "Link invalid or expired",
			"This link is invalid, was already used, or has expired. Ask the OverDrive app for a new one."
	case errors.As(err, &throttled):
		status, page.Title, page.Message = http.StatusTooManyRequests, "Too many attempts",
			"Too many attempts from your network. Wait a few minutes, then open the link again."
	default:
		apierror.Write(w, r.URL.Path, apierror.Internal("failed to verify email", err)) // logs the cause
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = verificationPage.Execute(w, page)
}

type resendVerificationBody struct {
	Email string `json:"email"`
}

// ResendEmailVerification sends a new verification link: always 202, whether or not the address
// has an unconfirmed account, so it reveals nothing.
func (c *AuthController) ResendEmailVerification(w http.ResponseWriter, r *http.Request) {
	var body resendVerificationBody
	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}
	if err := c.usecase.ResendEmailVerification(r.Context(), body.Email); err != nil {
		writeThrottledErr(w, r, err, func(err error) *apierror.Error {
			return apierror.Internal("failed to resend verification", err)
		})
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// classifyVerifyErr maps an AuthQueryUseCase.VerifyEmail error into the matching apierror.
func classifyVerifyErr(err error) *apierror.Error {
	if errors.Is(err, domain.ErrInvalidVerificationToken) {
		return apierror.InvalidField("VERIFICATION_TOKEN", "invalid or expired verification token", nil)
	}
	return apierror.Internal("failed to verify email", err)
}
