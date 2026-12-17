/**
##
## OverDrive 2026
## All Technical rights reserved
##
## user_token_validator_test.go - Unit tests for the end-user JWT validator.
##
*/

package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"overdrive/gateway/internal/core/domain"
	"overdrive/shared/authjwt"
)

// validatorSigner plays auth-service; the validator is only given validatorPublicKey.
var validatorSigner, validatorPublicKey = func() (*authjwt.Signer, string) {
	private, public := authjwt.GenerateKey()
	signer, err := authjwt.NewSigner(private)
	if err != nil {
		panic(err)
	}
	return signer, public
}()

func signUserToken(t *testing.T, signer *authjwt.Signer, role string, ttl time.Duration) string {
	t.Helper()
	token, err := signer.Sign(authjwt.Claims{UserID: "user-1", Role: role}, time.Now(), ttl)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return token
}

// TestNewUserTokenValidator_RequiresPublicKey proves the gateway cannot be built without
// AUTH_JWT_PUBLIC_KEY, nor with a value that is not an Ed25519 public key - in particular not
// with the private key, nor the old shared secret.
func TestNewUserTokenValidator_RequiresPublicKey(t *testing.T) {
	private, _ := authjwt.GenerateKey()
	for name, value := range map[string]string{"empty": "", "old shared secret": "dev-local-jwt-secret-0123456789abcdef", "private key": private} {
		if _, err := NewUserTokenValidator(value); err == nil || !strings.Contains(err.Error(), "AUTH_JWT_PUBLIC_KEY") {
			t.Fatalf("%s: expected an error naming AUTH_JWT_PUBLIC_KEY, got %v", name, err)
		}
	}
}

// TestUserTokenValidator_ValidateUserBearerHeader proves a valid token yields its role, each
// rejection maps to the domain reason the gateway turns into a distinct 401 code, and a token
// from another key, an HS256 token (even with the right claims) and the static gateway token are
// invalid.
func TestUserTokenValidator_ValidateUserBearerHeader(t *testing.T) {
	validator, err := NewUserTokenValidator(validatorPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if role, err := validator.ValidateUserBearerHeader("Bearer " + signUserToken(t, validatorSigner, "user", time.Minute)); err != nil || role != domain.RoleUser {
		t.Fatalf("expected a valid user JWT to be accepted with the user role, got %q, %v", role, err)
	}
	if role, err := validator.ValidateUserBearerHeader("Bearer " + signUserToken(t, validatorSigner, "admin", time.Minute)); err != nil || role != domain.RoleAdmin {
		t.Fatalf("expected the admin role to be returned, got %q, %v", role, err)
	}
	otherPrivate, _ := authjwt.GenerateKey()
	otherSigner, _ := authjwt.NewSigner(otherPrivate)
	hs256, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": authjwt.Issuer, "aud": authjwt.Audience, "sub": "user-1", "role": "admin", "exp": time.Now().Add(time.Minute).Unix()}).SignedString([]byte("a-shared-secret-0123456789abcdef-0123"))
	cases := map[string]struct {
		header string
		want   error
	}{
		"empty":        {"", domain.ErrMissingUserToken},
		"no scheme":    {signUserToken(t, validatorSigner, "user", time.Minute), domain.ErrMissingUserToken},
		"expired":      {"Bearer " + signUserToken(t, validatorSigner, "user", -time.Minute), domain.ErrUserTokenExpired},
		"another key":  {"Bearer " + signUserToken(t, otherSigner, "admin", time.Minute), domain.ErrInvalidUserToken},
		"HS256":        {"Bearer " + hs256, domain.ErrInvalidUserToken},
		"static token": {"Bearer gateway-static-token", domain.ErrInvalidUserToken},
	}
	for name, tc := range cases {
		if _, err := validator.ValidateUserBearerHeader(tc.header); !errors.Is(err, tc.want) {
			t.Fatalf("%s: expected %v, got %v", name, tc.want, err)
		}
	}
	if _, err := (UserTokenValidator{}).ValidateUserBearerHeader("Bearer x"); !errors.Is(err, domain.ErrInvalidUserToken) {
		t.Fatalf("zero validator: expected ErrInvalidUserToken, got %v", err)
	}
}
