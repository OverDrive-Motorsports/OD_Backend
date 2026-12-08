/**
##
## OverDrive 2026
## All Technical rights reserved
##
## auth_controller_test.go - Package httpadapter source file for services/auth-service/src/adapters/http.
##
*/

package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"overdrive/services/auth-service/src/core/domain"
)

// fakeAuthUseCase implements ports.AuthQueryUseCase for AuthController tests. Each method
// returns whatever canned result/error is configured, so every classifyXErr branch can be
// exercised directly.
type fakeAuthUseCase struct {
	loginResp *domain.LoginResponse
	loginErr  error

	registerResp *domain.RegistrationResponse
	registerErr  error

	verifyErr error
	gotToken  string
	resendErr error
	gotEmail  string

	refreshResp *domain.RefreshResponse
	refreshErr  error

	logoutErr       error
	gotRefreshToken string
	gotSessionID    string

	oauthProviders     []domain.OAuthProviderInfo
	oauthAuthorizeResp *domain.OAuthAuthorization
	oauthLoginResp     *domain.LoginResponse
	oauthRegisterResp  *domain.LoginResponse
	oauthErr           error

	gotProviderID string
	gotCallback   domain.OAuthCallback
	gotUsername   string
}

func (f *fakeAuthUseCase) ListOAuthProviders() []domain.OAuthProviderInfo {
	return f.oauthProviders
}

func (f *fakeAuthUseCase) OAuthAuthorize(providerID string) (*domain.OAuthAuthorization, error) {
	f.gotProviderID = providerID
	return f.oauthAuthorizeResp, f.oauthErr
}

func (f *fakeAuthUseCase) OAuthLogin(ctx context.Context, providerID string, callback domain.OAuthCallback) (*domain.LoginResponse, error) {
	f.gotProviderID, f.gotCallback = providerID, callback
	return f.oauthLoginResp, f.oauthErr
}

func (f *fakeAuthUseCase) OAuthRegister(ctx context.Context, providerID string, callback domain.OAuthCallback, username string) (*domain.LoginResponse, error) {
	f.gotProviderID, f.gotCallback, f.gotUsername = providerID, callback, username
	return f.oauthRegisterResp, f.oauthErr
}

func (f *fakeAuthUseCase) Login(ctx context.Context, email string, password string) (*domain.LoginResponse, error) {
	return f.loginResp, f.loginErr
}

func (f *fakeAuthUseCase) Register(ctx context.Context, email string, password string, userName string) (*domain.RegistrationResponse, error) {
	return f.registerResp, f.registerErr
}

func (f *fakeAuthUseCase) VerifyEmail(ctx context.Context, token string) error {
	f.gotToken = token
	return f.verifyErr
}

func (f *fakeAuthUseCase) ResendEmailVerification(ctx context.Context, email string) error {
	f.gotEmail = email
	return f.resendErr
}

func (f *fakeAuthUseCase) Refresh(ctx context.Context, refreshToken string, sessionID string) (*domain.RefreshResponse, error) {
	return f.refreshResp, f.refreshErr
}

func (f *fakeAuthUseCase) Logout(ctx context.Context, refreshToken string, sessionID string) error {
	f.gotRefreshToken, f.gotSessionID = refreshToken, sessionID
	return f.logoutErr
}

func (f *fakeAuthUseCase) VerifyToken(tokenString string) (string, error) {
	panic("not used by AuthController")
}

// errorEnvelope mirrors shared/apierror's client-facing JSON shape.
type errorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Status  int    `json:"status"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeErrorEnvelope(t *testing.T, body []byte) errorEnvelope {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("failed to decode error envelope: %v (body: %s)", err, body)
	}
	return env
}

// TestAuthController_Login_Success proves a valid body reaches the usecase and its response is
// written back as-is with a 200.
func TestAuthController_Login_Success(t *testing.T) {
	usecase := &fakeAuthUseCase{loginResp: &domain.LoginResponse{Token: "t", SessionID: "s1"}}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"a@b.com","password":"pw"}`))
	rec := httptest.NewRecorder()
	controller.Login(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d, body=%s", rec.Code, rec.Body.String())
	}
}

// TestAuthController_Login_MalformedBody proves an undecodable JSON body is rejected with 400
// before the usecase is ever consulted.
func TestAuthController_Login_MalformedBody(t *testing.T) {
	usecase := &fakeAuthUseCase{loginErr: errors.New("must not be called")}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{not json`))
	rec := httptest.NewRecorder()
	controller.Login(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed body, got %d", rec.Code)
	}
}

// TestAuthController_Login_InvalidCredentials proves ErrInvalidCredentials is classified as
// 401, with the client-facing message never containing the raw sentinel error text (there is
// none to leak here, but this pins the mapping regardless).
func TestAuthController_Login_InvalidCredentials(t *testing.T) {
	usecase := &fakeAuthUseCase{loginErr: domain.ErrInvalidCredentials}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"a@b.com","password":"wrong"}`))
	rec := httptest.NewRecorder()
	controller.Login(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	env := decodeErrorEnvelope(t, rec.Body.Bytes())
	if env.Error.Status != http.StatusUnauthorized {
		t.Fatalf("expected envelope status 401, got %d", env.Error.Status)
	}
}

// TestAuthController_Login_GenericFailure proves an unclassified repository-level failure is
// reported as 500, and that the fake usecase's real underlying error text never leaks into the
// client-facing response body.
func TestAuthController_Login_GenericFailure(t *testing.T) {
	technicalDetail := "pq: connection refused to postgres replica-7"
	usecase := &fakeAuthUseCase{loginErr: errors.New(technicalDetail)}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"a@b.com","password":"pw"}`))
	rec := httptest.NewRecorder()
	controller.Login(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), technicalDetail) {
		t.Fatalf("expected the technical error detail to never leak into the response body, got %s", rec.Body.String())
	}
}

// TestAuthController_Register_Success proves a registration answers 201 with
// {"emailVerificationRequired":true} and no session or token.
func TestAuthController_Register_Success(t *testing.T) {
	usecase := &fakeAuthUseCase{registerResp: &domain.RegistrationResponse{EmailVerificationRequired: true}}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`{"email":"a@b.com","password":"pw","username":"a"}`))
	rec := httptest.NewRecorder()
	controller.Register(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != `{"emailVerificationRequired":true}` {
		t.Fatalf("body = %s", body)
	}
}

// TestAuthController_Register_MalformedBody proves the same 400 guard applies to Register.
func TestAuthController_Register_MalformedBody(t *testing.T) {
	usecase := &fakeAuthUseCase{}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	controller.Register(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

// TestAuthController_Register_DuplicateEmail proves ErrEmailAlreadyRegistered is classified as
// 409.
func TestAuthController_Register_DuplicateEmail(t *testing.T) {
	usecase := &fakeAuthUseCase{registerErr: domain.ErrEmailAlreadyRegistered}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`{"email":"a@b.com","password":"pw","username":"a"}`))
	rec := httptest.NewRecorder()
	controller.Register(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d", rec.Code)
	}
}

// TestAuthController_Register_GenericFailure proves a generic error is a 500 without leaking
// its technical detail.
func TestAuthController_Register_GenericFailure(t *testing.T) {
	technicalDetail := "insert failed: unique constraint violated on shadow column"
	usecase := &fakeAuthUseCase{registerErr: errors.New(technicalDetail)}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`{"email":"a@b.com","password":"pw","username":"a"}`))
	rec := httptest.NewRecorder()
	controller.Register(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), technicalDetail) {
		t.Fatalf("expected the technical error detail to never leak into the response body, got %s", rec.Body.String())
	}
}

// TestAuthController_Refresh_Success proves the normal-case path.
func TestAuthController_Refresh_Success(t *testing.T) {
	usecase := &fakeAuthUseCase{refreshResp: &domain.RefreshResponse{Token: "t"}}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`{"sessionId":"s1","refreshToken":"rt"}`))
	rec := httptest.NewRecorder()
	controller.Refresh(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

// TestAuthController_Refresh_MalformedBody proves the same 400 guard applies to Refresh.
func TestAuthController_Refresh_MalformedBody(t *testing.T) {
	usecase := &fakeAuthUseCase{}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`not json`))
	rec := httptest.NewRecorder()
	controller.Refresh(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

// TestAuthController_Refresh_InvalidSession proves ErrInvalidSession maps to 401.
func TestAuthController_Refresh_InvalidSession(t *testing.T) {
	usecase := &fakeAuthUseCase{refreshErr: domain.ErrInvalidSession}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`{"sessionId":"missing","refreshToken":"rt"}`))
	rec := httptest.NewRecorder()
	controller.Refresh(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

// TestAuthController_Refresh_InvalidToken proves ErrInvalidToken also maps to 401 (both
// session-related failures share the same status, per classifyRefreshErr, even though they're
// distinguishable sentinels unlike Login's anti-enumeration case).
func TestAuthController_Refresh_InvalidToken(t *testing.T) {
	usecase := &fakeAuthUseCase{refreshErr: domain.ErrInvalidToken}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`{"sessionId":"s1","refreshToken":"wrong"}`))
	rec := httptest.NewRecorder()
	controller.Refresh(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
}

// TestAuthController_Refresh_GenericFailure proves a generic error is a 500 without leaking
// its technical detail.
func TestAuthController_Refresh_GenericFailure(t *testing.T) {
	technicalDetail := "context deadline exceeded talking to postgres"
	usecase := &fakeAuthUseCase{refreshErr: errors.New(technicalDetail)}
	controller := NewAuthController(usecase)

	req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`{"sessionId":"s1","refreshToken":"rt"}`))
	rec := httptest.NewRecorder()
	controller.Refresh(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), technicalDetail) {
		t.Fatalf("expected the technical error detail to never leak into the response body, got %s", rec.Body.String())
	}
}

// TestAuthController_Refresh_ExpiredOrReusedIs401 proves an expired session and a reused
// refresh token both answer 401, telling the client to log in again.
func TestAuthController_Refresh_ExpiredOrReusedIs401(t *testing.T) {
	for _, sentinel := range []error{domain.ErrSessionExpired, domain.ErrRefreshTokenReused} {
		t.Run(sentinel.Error(), func(t *testing.T) {
			usecase := &fakeAuthUseCase{refreshErr: errors.Join(sentinel, errors.New("db detail"))}
			controller := NewAuthController(usecase)

			req := httptest.NewRequest(http.MethodPost, "/refresh", strings.NewReader(`{"sessionId":"s1","refreshToken":"rt"}`))
			rec := httptest.NewRecorder()
			controller.Refresh(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
			if strings.Contains(rec.Body.String(), "db detail") {
				t.Fatalf("cause leaked into the response: %s", rec.Body.String())
			}
		})
	}
}

// TestAuthController_Logout proves POST /logout forwards the session ID and refresh token from
// the body through the real router and maps every outcome: 204 on success, 400 on a malformed
// body, 401 for a wrong or reused token, 500 without detail otherwise.
func TestAuthController_Logout(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		err        error
		wantStatus int
	}{
		{"success", `{"sessionId":"s1","refreshToken":"rt"}`, nil, http.StatusNoContent},
		{"malformed body", `not json`, nil, http.StatusBadRequest},
		{"wrong token", `{"sessionId":"s1","refreshToken":"rt"}`, domain.ErrInvalidToken, http.StatusUnauthorized},
		{"reused token", `{"sessionId":"s1","refreshToken":"rt"}`, domain.ErrRefreshTokenReused, http.StatusUnauthorized},
		{"failure", `{"sessionId":"s1","refreshToken":"rt"}`, errors.New("postgres connection refused"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usecase := &fakeAuthUseCase{logoutErr: tc.err}
			router := NewRouter(NewHealthController(nil), NewSessionController(nil), NewAuthController(usecase), usecase)

			req := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "postgres") {
				t.Fatalf("cause leaked into the response: %s", rec.Body.String())
			}
			if tc.wantStatus != http.StatusBadRequest && (usecase.gotSessionID != "s1" || usecase.gotRefreshToken != "rt") {
				t.Fatalf("usecase got session %q token %q, want s1/rt", usecase.gotSessionID, usecase.gotRefreshToken)
			}
		})
	}
}

// TestAuthRoutes_StrictBodies proves every auth route reading a body refuses, through the real
// router and before the usecase runs, a field it does not declare (the message names it, e.g.
// "displayName" sent instead of "username"), and data after the JSON object.
func TestAuthRoutes_StrictBodies(t *testing.T) {
	routes := map[string]string{
		"/login":                 `{"email":"a@b.com","password":"password123"`,
		"/register":              `{"email":"a@b.com","password":"password123","username":"max"`,
		"/refresh":               `{"sessionId":"s1","refreshToken":"rt"`,
		"/logout":                `{"sessionId":"s1","refreshToken":"rt"`,
		"/oauth/google/login":    `{"code":"c","state":"s","codeVerifier":"v"`,
		"/oauth/google/register": `{"code":"c","state":"s","codeVerifier":"v","username":"max"`,
	}
	for path, open := range routes {
		t.Run(path, func(t *testing.T) {
			usecase := &fakeAuthUseCase{
				loginErr: errors.New("reached"), registerErr: errors.New("reached"), refreshErr: errors.New("reached"),
				logoutErr: errors.New("reached"), oauthErr: errors.New("reached"),
			}
			router := NewRouter(NewHealthController(nil), NewSessionController(nil), NewAuthController(usecase), usecase)
			serve := func(body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
				return rec
			}

			if rec := serve(open + `}`); rec.Code != http.StatusInternalServerError {
				t.Fatalf("valid body: status = %d, want the fake usecase's 500 (body=%s)", rec.Code, rec.Body.String())
			}

			rec := serve(open + `,"displayName":"max"}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("unknown field: status = %d, want 400", rec.Code)
			}
			if env := decodeErrorEnvelope(t, rec.Body.Bytes()); env.Error.Code != "VALIDATION_ERROR" || !strings.Contains(env.Error.Message, `"displayName"`) {
				t.Fatalf("unknown field: error = %+v, want VALIDATION_ERROR naming displayName", env.Error)
			}

			for _, trailing := range []string{`} {}`, `}garbage`, `}]`} {
				if rec := serve(open + trailing); rec.Code != http.StatusBadRequest {
					t.Fatalf("trailing %q: status = %d, want 400", trailing, rec.Code)
				}
			}
		})
	}
}

// TestAuthController_Register_InvalidField proves a ValidationError is a 400 whose code names
// the field (INVALID_EMAIL, INVALID_PASSWORD, INVALID_USERNAME) and whose message is the
// validation message.
func TestAuthController_Register_InvalidField(t *testing.T) {
	for _, field := range []string{domain.FieldEmail, domain.FieldPassword, domain.FieldUsername} {
		t.Run(field, func(t *testing.T) {
			usecase := &fakeAuthUseCase{registerErr: &domain.ValidationError{Field: field, Message: "rule broken"}}
			controller := NewAuthController(usecase)

			req := httptest.NewRequest(http.MethodPost, "/register", strings.NewReader(`{"email":"a","password":"b","username":"c"}`))
			rec := httptest.NewRecorder()
			controller.Register(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			env := decodeErrorEnvelope(t, rec.Body.Bytes())
			if env.Error.Code != "INVALID_"+field || env.Error.Message != "rule broken" {
				t.Fatalf("error = %+v, want INVALID_%s / rule broken", env.Error, field)
			}
		})
	}
}
