/**
##
## OverDrive 2026
## All Technical rights reserved
##
## email_verification_controller_test.go - Tests of the email verification routes.
##
*/

package httpadapter

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"overdrive/services/auth-service/src/core/domain"
)

func serveAuth(usecase *fakeAuthUseCase, method string, target string, body string) *httptest.ResponseRecorder {
	router := NewRouter(NewHealthController(nil), NewSessionController(nil), NewAuthController(usecase), usecase)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

// TestLogin_EmailNotVerifiedIs403 proves an unconfirmed account's login (right password) is a
// 403 EMAIL_NOT_VERIFIED, distinct from the 401 of wrong credentials.
func TestLogin_EmailNotVerifiedIs403(t *testing.T) {
	rec := serveAuth(&fakeAuthUseCase{loginErr: domain.ErrEmailNotVerified}, http.MethodPost, "/login", `{"email":"a@b.com","password":"password123"}`)
	if env := decodeErrorEnvelope(t, rec.Body.Bytes()); rec.Code != http.StatusForbidden || env.Error.Code != "EMAIL_NOT_VERIFIED" {
		t.Fatalf("status %d code %q, want 403 EMAIL_NOT_VERIFIED", rec.Code, env.Error.Code)
	}
}

// TestPostVerifyEmail proves POST /verify-email forwards the token and answers 204, 400
// INVALID_VERIFICATION_TOKEN, 429 or 500 without detail; unknown fields are refused.
func TestPostVerifyEmail(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"valid", nil, http.StatusNoContent, ""},
		{"invalid", domain.ErrInvalidVerificationToken, http.StatusBadRequest, "INVALID_VERIFICATION_TOKEN"},
		{"throttled", &domain.TooManyAttemptsError{RetryAfter: time.Second}, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED"},
		{"failure", errors.New("postgres down"), http.StatusInternalServerError, "INTERNAL_ERROR"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usecase := &fakeAuthUseCase{verifyErr: tc.err}
			rec := serveAuth(usecase, http.MethodPost, "/verify-email", `{"token":"abc"}`)
			if rec.Code != tc.wantStatus || usecase.gotToken != "abc" {
				t.Fatalf("status %d token %q, want %d / abc", rec.Code, usecase.gotToken, tc.wantStatus)
			}
			if tc.wantCode != "" {
				if env := decodeErrorEnvelope(t, rec.Body.Bytes()); env.Error.Code != tc.wantCode || strings.Contains(rec.Body.String(), "postgres") {
					t.Fatalf("error = %+v, want %s without detail", env.Error, tc.wantCode)
				}
			}
		})
	}
	if rec := serveAuth(&fakeAuthUseCase{}, http.MethodPost, "/verify-email", `{"token":"abc","userId":"u"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d, want 400", rec.Code)
	}
}

// TestGetVerifyEmail proves the link of the email answers an HTML page, never cached: 200 when
// confirmed, 400 for an invalid link, 429 when throttled, and the JSON 500 for a server error.
// The page shows fixed text only (no echo of the token).
func TestGetVerifyEmail(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantText   string
	}{
		{"confirmed", nil, http.StatusOK, "Email address confirmed"},
		{"invalid", domain.ErrInvalidVerificationToken, http.StatusBadRequest, "invalid or expired"},
		{"throttled", &domain.TooManyAttemptsError{RetryAfter: time.Minute}, http.StatusTooManyRequests, "Too many attempts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usecase := &fakeAuthUseCase{verifyErr: tc.err}
			rec := serveAuth(usecase, http.MethodGet, "/verify-email?token=%3Cscript%3Etok", "")
			if rec.Code != tc.wantStatus || usecase.gotToken != "<script>tok" {
				t.Fatalf("status %d token %q, want %d", rec.Code, usecase.gotToken, tc.wantStatus)
			}
			if rec.Header().Get("Content-Type") != "text/html; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("headers = %v", rec.Header())
			}
			body := rec.Body.String()
			if !strings.Contains(body, tc.wantText) || strings.Contains(body, "script") || strings.Contains(body, "tok") {
				t.Fatalf("page = %s", body)
			}
		})
	}
	rec := serveAuth(&fakeAuthUseCase{verifyErr: errors.New("postgres down")}, http.MethodGet, "/verify-email?token=t", "")
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "postgres") {
		t.Fatalf("failure: %d %s", rec.Code, rec.Body.String())
	}
}

// TestResendEmailVerification_Route proves POST /verify-email/resend answers 202 whatever the
// address (the use case decides nothing visible), 429 when throttled, 400 for a bad body.
func TestResendEmailVerification_Route(t *testing.T) {
	usecase := &fakeAuthUseCase{}
	if rec := serveAuth(usecase, http.MethodPost, "/verify-email/resend", `{"email":"a@b.com"}`); rec.Code != http.StatusAccepted || usecase.gotEmail != "a@b.com" {
		t.Fatalf("status %d email %q, want 202 / a@b.com", rec.Code, usecase.gotEmail)
	}
	throttled := &fakeAuthUseCase{resendErr: &domain.TooManyAttemptsError{RetryAfter: time.Minute}}
	if rec := serveAuth(throttled, http.MethodPost, "/verify-email/resend", `{"email":"a@b.com"}`); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("throttled: %d Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := serveAuth(&fakeAuthUseCase{}, http.MethodPost, "/verify-email/resend", `{"mail":"a@b.com"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d, want 400", rec.Code)
	}
}
