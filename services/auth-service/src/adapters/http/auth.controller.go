/**
##
## OverDrive 2026
## All Technical rights reserved
##
## session.service.go - Package ports source file for services/auth-service/src/core/ports.
##
*/

package httpadapter

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"overdrive/services/auth-service/src/core/domain"
	"overdrive/services/auth-service/src/core/ports"
	"overdrive/shared/apierror"
	"strconv"
	"strings"
)

type AuthController struct {
	usecase ports.AuthQueryUseCase
}

func NewAuthController(usecase ports.AuthQueryUseCase) *AuthController {
	return &AuthController{usecase: usecase}
}

type loginBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// Login Allow the user to login with its credentials. Returns the created session
func (c *AuthController) Login(w http.ResponseWriter, r *http.Request) {
	var body loginBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}
	session, err := c.usecase.Login(r.Context(), body.Email, body.Password)
	if err != nil {
		writeThrottledErr(w, r, err, classifyLoginErr)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

type registerBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Username string `json:"username"`
}

// Register creates a password account (201). It opens no session: the account can log in once
// its email is confirmed through the link just sent.
func (c *AuthController) Register(w http.ResponseWriter, r *http.Request) {
	var body registerBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}

	registration, err := c.usecase.Register(r.Context(), body.Email, body.Password, body.Username)
	if err != nil {
		writeThrottledErr(w, r, err, classifyRegisterErr)
		return
	}
	writeJSON(w, http.StatusCreated, registration)
}

// ListOAuthProviders returns the OAuth providers enabled on this instance.
func (c *AuthController) ListOAuthProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, c.usecase.ListOAuthProviders())
}

// OAuthAuthorize starts an OAuth flow and returns the consent URL, state and PKCE verifier.
func (c *AuthController) OAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	authorization, err := c.usecase.OAuthAuthorize(r.PathValue("providerId"))
	if err != nil {
		apierror.Write(w, r.URL.Path, classifyOAuthErr(err))
		return
	}
	writeJSON(w, http.StatusOK, authorization)
}

type oauthCallbackBody struct {
	Code         string `json:"code"`
	State        string `json:"state"`
	CodeVerifier string `json:"codeVerifier"`
}

func (b oauthCallbackBody) toDomain() domain.OAuthCallback {
	return domain.OAuthCallback{Code: b.Code, State: b.State, CodeVerifier: b.CodeVerifier}
}

// OAuthLogin signs in with the authorization code returned by the provider redirect.
func (c *AuthController) OAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body oauthCallbackBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}

	session, err := c.usecase.OAuthLogin(r.Context(), r.PathValue("providerId"), body.toDomain())
	if err != nil {
		apierror.Write(w, r.URL.Path, classifyOAuthErr(err))
		return
	}
	writeJSON(w, http.StatusOK, session)
}

type oauthRegisterBody struct {
	oauthCallbackBody
	Username string `json:"username"`
}

// OAuthRegister creates an account from the provider identity and signs it in.
func (c *AuthController) OAuthRegister(w http.ResponseWriter, r *http.Request) {
	var body oauthRegisterBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}

	session, err := c.usecase.OAuthRegister(r.Context(), r.PathValue("providerId"), body.toDomain(), body.Username)
	if err != nil {
		writeThrottledErr(w, r, err, classifyOAuthErr)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

type refreshBody struct {
	SessionID    string `json:"sessionId"`
	RefreshToken string `json:"refreshToken"`
}

// Refresh exchanges the session's refresh token for a new access token and refresh token.
func (c *AuthController) Refresh(w http.ResponseWriter, r *http.Request) {
	var body refreshBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}

	session, err := c.usecase.Refresh(r.Context(), body.RefreshToken, body.SessionID)
	if err != nil {
		writeThrottledErr(w, r, err, classifyRefreshErr)
		return
	}
	writeJSON(w, http.StatusOK, session)
}

// Logout revokes the session identified by sessionId, proven by its current refreshToken
// (same body as Refresh). It answers 204, also when the session is already gone or expired.
func (c *AuthController) Logout(w http.ResponseWriter, r *http.Request) {
	var body refreshBody

	if err := decodeBody(r, &body); err != nil {
		apierror.Write(w, r.URL.Path, classifyBodyErr(err))
		return
	}

	if err := c.usecase.Logout(r.Context(), body.RefreshToken, body.SessionID); err != nil {
		writeThrottledErr(w, r, err, classifyLogoutErr)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// errTrailingData is returned by decodeBody when the body holds more than one JSON value.
var errTrailingData = errors.New("unexpected data after the JSON object")

// decodeBody decodes the request's JSON body into dst strictly: a field dst does not declare is
// refused (a client sending "displayName" instead of "username" must hear about it, not get an
// account without a name), and so is anything after the JSON value. Bodies are size-limited by
// limitBody at routing.
func decodeBody(r *http.Request, dst any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra json.RawMessage
	switch err := decoder.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return err
	default:
		return errTrailingData
	}
}

// classifyBodyErr maps a decodeBody error into the matching apierror: 413 over the size limit,
// otherwise 400, naming the field for an unknown one (the field name is the client's own input,
// and the JSON-escaped form encoding/json reports is safe to echo).
func classifyBodyErr(err error) *apierror.Error {
	if field, unknown := strings.CutPrefix(err.Error(), "json: unknown field "); unknown {
		return apierror.Validation("unknown field "+field, err)
	}
	return apierror.RequestBody("invalid request body", err)
}

// writeThrottledErr writes err as classify maps it, except a *domain.TooManyAttemptsError:
// that one is a 429 RATE_LIMIT_EXCEEDED with Retry-After, in whole seconds rounded up.
func writeThrottledErr(w http.ResponseWriter, r *http.Request, err error, classify func(error) *apierror.Error) {
	var throttled *domain.TooManyAttemptsError
	if errors.As(err, &throttled) {
		seconds := int64(math.Ceil(throttled.RetryAfter.Seconds()))
		w.Header().Set("Retry-After", strconv.FormatInt(max(seconds, 1), 10))
		apierror.Write(w, r.URL.Path, apierror.RateLimitExceeded("too many failed attempts, retry later", err))
		return
	}
	apierror.Write(w, r.URL.Path, classify(err))
}

// classifyLoginErr maps an AuthQueryUseCase.Login error into the matching apierror.
func classifyLoginErr(err error) *apierror.Error {
	if errors.Is(err, domain.ErrInvalidCredentials) {
		return apierror.Unauthorized("invalid credentials", nil)
	}
	if errors.Is(err, domain.ErrEmailNotVerified) {
		return apierror.New(codeEmailNotVerified, apierror.StatusForbidden, "email address not verified: follow the link sent at registration", nil)
	}
	return apierror.Internal("failed to process login", err)
}

// classifyRegisterErr maps an AuthQueryUseCase.Register error into the matching apierror: an
// invalid field is a 400 INVALID_<FIELD> carrying the validation message.
func classifyRegisterErr(err error) *apierror.Error {
	var invalid *domain.ValidationError
	if errors.As(err, &invalid) {
		return apierror.InvalidField(invalid.Field, invalid.Message, err)
	}
	if errors.Is(err, domain.ErrEmailAlreadyRegistered) {
		return apierror.AlreadyExists("EMAIL", "email already registered", nil)
	}
	return apierror.Internal("failed to process registration", err)
}

// classifyRefreshErr maps an AuthQueryUseCase.Refresh error into the matching apierror.
func classifyRefreshErr(err error) *apierror.Error {
	if errors.Is(err, domain.ErrInvalidSession) {
		return apierror.Unauthorized("invalid session", nil)
	}
	if errors.Is(err, domain.ErrInvalidToken) {
		return apierror.Unauthorized("invalid token", nil)
	}
	if errors.Is(err, domain.ErrSessionExpired) {
		return apierror.Unauthorized("session expired", err)
	}
	if errors.Is(err, domain.ErrRefreshTokenReused) {
		return apierror.Unauthorized("refresh token reused, session revoked", err)
	}
	return apierror.Internal("failed to process refresh", err)
}

// classifyLogoutErr maps an AuthQueryUseCase.Logout error into the matching apierror.
func classifyLogoutErr(err error) *apierror.Error {
	if errors.Is(err, domain.ErrInvalidToken) {
		return apierror.Unauthorized("invalid token", nil)
	}
	if errors.Is(err, domain.ErrRefreshTokenReused) {
		return apierror.Unauthorized("refresh token reused, session revoked", err)
	}
	return apierror.Internal("failed to process logout", err)
}

// classifyOAuthErr maps an AuthQueryUseCase OAuth error into the matching apierror.
func classifyOAuthErr(err error) *apierror.Error {
	switch {
	case errors.Is(err, domain.ErrUnknownOAuthProvider):
		return apierror.NotFound("OAUTH_PROVIDER", "unknown oauth provider", nil)
	case errors.Is(err, domain.ErrInvalidOAuthState):
		return apierror.Unauthorized("invalid, expired or already used oauth state", nil)
	case errors.Is(err, domain.ErrOAuthExchangeFailed):
		return apierror.Unauthorized("oauth authentication failed", err)
	case errors.Is(err, domain.ErrOAuthEmailNotVerified):
		return apierror.Forbidden("oauth provider email is not verified", nil)
	case errors.Is(err, domain.ErrOAuthAccountNotLinked):
		return apierror.NotFound("OAUTH_ACCOUNT", "no account linked to this oauth identity", nil)
	case errors.Is(err, domain.ErrOAuthAccountAlreadyLinked):
		return apierror.AlreadyExists("OAUTH_ACCOUNT", "oauth identity already linked to an account", nil)
	case errors.Is(err, domain.ErrEmailAlreadyRegistered):
		return apierror.AlreadyExists("EMAIL", "email already registered", nil)
	}
	return apierror.Internal("failed to process oauth authentication", err)
}
