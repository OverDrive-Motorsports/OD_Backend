/**
##
## OverDrive 2026
## All Technical rights reserved
##
## authjwt_test.go - Unit tests for the shared access-token signer and verifier.
##
*/

package authjwt

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// newPair returns a signer and a verifier built from a fresh key pair, through the same string
// formats as the environment variables.
func newPair(t *testing.T) (*Signer, *Verifier) {
	t.Helper()
	private, public := GenerateKey()
	signer, err := NewSigner(private)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	verifier, err := NewVerifier(public)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	return signer, verifier
}

func mustSign(t *testing.T, signer *Signer, claims Claims, ttl time.Duration) string {
	t.Helper()
	token, err := signer.Sign(claims, time.Now(), ttl)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	return token
}

// signRaw signs arbitrary claims and headers with key, to build the tokens the Signer refuses to
// produce.
func signRaw(t *testing.T, method jwt.SigningMethod, key any, header map[string]any, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	for name, value := range header {
		if value == nil {
			delete(token.Header, name)
		} else {
			token.Header[name] = value
		}
	}
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signed
}

// ecdsaKeys returns a P-256 key pair in the env formats: a valid key, of the wrong kind.
func ecdsaKeys(t *testing.T) (keys struct{ private, public string }) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, _ := x509.MarshalPKCS8PrivateKey(key)
	publicDER, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	keys.private, keys.public = base64.StdEncoding.EncodeToString(privateDER), base64.StdEncoding.EncodeToString(publicDER)
	return keys
}

func accessClaims() jwt.MapClaims {
	return jwt.MapClaims{"iss": Issuer, "aud": Audience, "sub": "user-1", "role": RoleUser, "exp": time.Now().Add(time.Minute).Unix()}
}

// TestSigner_TokenShape proves an access token carries iss, aud and the at+jwt type, the key's
// kid, and only sub, role, iat and exp besides: no personal data.
func TestSigner_TokenShape(t *testing.T) {
	signer, _ := newPair(t)
	token := mustSign(t, signer, Claims{UserID: "user-1", Role: RoleAdmin}, time.Minute)

	parsed, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Header["alg"] != "EdDSA" || parsed.Header["typ"] != TokenType || parsed.Header["kid"] != KeyID(signer.PublicKey()) {
		t.Fatalf("unexpected header %v", parsed.Header)
	}
	claims := parsed.Claims.(jwt.MapClaims)
	var names []string
	for name := range claims {
		names = append(names, name)
	}
	if len(claims) != 6 || claims["iss"] != Issuer || claims["aud"] != Audience || claims["sub"] != "user-1" || claims["role"] != RoleAdmin {
		t.Fatalf("unexpected claims %v", claims)
	}
	for _, name := range []string{"iat", "exp"} {
		if _, ok := claims[name]; !ok {
			t.Fatalf("missing %s in %v", name, names)
		}
	}
}

// TestSigner_RefusesBadClaims proves the signer never issues a token without a user or with an
// unknown role.
func TestSigner_RefusesBadClaims(t *testing.T) {
	signer, _ := newPair(t)
	for _, claims := range []Claims{{UserID: " ", Role: RoleUser}, {UserID: "u", Role: ""}, {UserID: "u", Role: "superuser"}} {
		if _, err := signer.Sign(claims, time.Now(), time.Minute); err == nil {
			t.Fatalf("%+v: expected a refusal", claims)
		}
	}
}

// TestNewSigner_Keys proves the private key is read as PEM or one-line base64 PKCS #8, and that
// an empty value, a public key, a non-Ed25519 key or garbage is refused.
func TestNewSigner_Keys(t *testing.T) {
	private, public := GenerateKey()
	der, _ := base64.StdEncoding.DecodeString(private)
	asPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	for name, value := range map[string]string{"base64": private, "PEM": asPEM, "padded": "  " + private + "\n"} {
		if _, err := NewSigner(value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	if _, err := NewSigner("  "); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("empty: expected ErrMissingKey, got %v", err)
	}
	for name, value := range map[string]string{
		"public key":  public,
		"two keys":    private + "," + private,
		"not base64":  "not a key!",
		"PEM of type": strings.Replace(asPEM, "PRIVATE KEY", "PUBLIC KEY", 2),
		"garbage DER": base64.StdEncoding.EncodeToString([]byte("garbage")),
		"ECDSA key":   ecdsaKeys(t).private,
		"bad PEM":     asPEM + "trailing garbage",
		"PEM, no key": "-----BEGIN nothing",
	} {
		if _, err := NewSigner(value); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("%s: expected ErrInvalidKey, got %v", name, err)
		}
	}
}

// TestNewVerifier_Keys proves the public keys are read as PEM blocks or comma-separated base64,
// and that an empty value or a private key is refused: a consumer can never be handed the
// signing key by mistake.
func TestNewVerifier_Keys(t *testing.T) {
	private, public := GenerateKey()
	_, otherPublic := GenerateKey()
	der, _ := base64.StdEncoding.DecodeString(public)
	otherDER, _ := base64.StdEncoding.DecodeString(otherPublic)
	asPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})) + string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: otherDER}))
	for name, value := range map[string]string{"one": public, "two": public + ", " + otherPublic, "PEM": asPEM} {
		if _, err := NewVerifier(value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := NewVerifier(""); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("empty: expected ErrMissingKey, got %v", err)
	}
	for name, value := range map[string]string{"private key": private, "ECDSA key": ecdsaKeys(t).public, "garbage DER": "Z2FyYmFnZQ==", "not base64": "%%"} {
		if _, err := NewVerifier(value); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("%s: expected ErrInvalidKey, got %v", name, err)
		}
	}
	if _, err := NewVerifierFromKeys(ed25519.PublicKey("short")); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("short key: expected ErrInvalidKey, got %v", err)
	}
	if _, err := NewVerifierFromKeys(); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("no keys: expected ErrMissingKey, got %v", err)
	}
}

// TestVerifier_Rotation proves a verifier holding two public keys accepts tokens of both
// signers, and one holding only the new key refuses the old signer's tokens.
func TestVerifier_Rotation(t *testing.T) {
	oldSigner, _ := newPair(t)
	newSigner, _ := newPair(t)
	both, err := NewVerifierFromKeys(oldSigner.PublicKey(), newSigner.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	for name, signer := range map[string]*Signer{"old": oldSigner, "new": newSigner} {
		if _, err := both.Verify(mustSign(t, signer, Claims{UserID: "user-1", Role: RoleUser}, time.Minute)); err != nil {
			t.Fatalf("%s key: %v", name, err)
		}
	}
	onlyNew, _ := NewVerifierFromKeys(newSigner.PublicKey())
	if _, err := onlyNew.Verify(mustSign(t, oldSigner, Claims{UserID: "user-1", Role: RoleUser}, time.Minute)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("retired key: expected ErrInvalidToken, got %v", err)
	}
}

// TestVerifier_Verify proves a valid token yields its `sub`, an expired one is ErrTokenExpired,
// and every other defect is ErrInvalidToken: another key, a missing or unknown kid, the `none`
// algorithm, an HS256 token (what the old shared secret signed, and what the OAuth state is), a
// missing or wrong typ, iss or aud, a missing / empty / non-string `sub`, a missing `exp`,
// garbage.
func TestVerifier_Verify(t *testing.T) {
	signer, verifier := newPair(t)
	_, otherPrivate, _ := ed25519.GenerateKey(rand.Reader)
	kid := KeyID(signer.PublicKey())
	key := signer.key
	header := map[string]any{"typ": TokenType, "kid": kid}
	with := func(change func(jwt.MapClaims)) jwt.MapClaims {
		claims := accessClaims()
		change(claims)
		return claims
	}

	userID, err := verifier.Verify(mustSign(t, signer, Claims{UserID: "user-1", Role: RoleUser}, time.Minute))
	if err != nil || userID != "user-1" {
		t.Fatalf("valid token: got %q, %v", userID, err)
	}
	if _, err := verifier.Verify(signRaw(t, jwt.SigningMethodEdDSA, key, map[string]any{"typ": "application/at+jwt", "kid": kid}, accessClaims())); err != nil {
		t.Fatalf("media type form of typ: %v", err)
	}
	if _, err := verifier.Verify(mustSign(t, signer, Claims{UserID: "user-1", Role: RoleUser}, -time.Minute)); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expired token: expected ErrTokenExpired, got %v", err)
	}

	invalid := map[string]string{
		"another key":    signRaw(t, jwt.SigningMethodEdDSA, otherPrivate, header, accessClaims()),
		"no kid":         signRaw(t, jwt.SigningMethodEdDSA, key, map[string]any{"typ": TokenType}, accessClaims()),
		"unknown kid":    signRaw(t, jwt.SigningMethodEdDSA, key, map[string]any{"typ": TokenType, "kid": "nope"}, accessClaims()),
		"alg none":       signRaw(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, header, accessClaims()),
		"HS256":          signRaw(t, jwt.SigningMethodHS256, []byte("a-shared-secret-long-enough-for-hs256"), header, accessClaims()),
		"no typ":         signRaw(t, jwt.SigningMethodEdDSA, key, map[string]any{"typ": nil, "kid": kid}, accessClaims()),
		"typ JWT":        signRaw(t, jwt.SigningMethodEdDSA, key, map[string]any{"typ": "JWT", "kid": kid}, accessClaims()),
		"no iss":         signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { delete(c, "iss") })),
		"other iss":      signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { c["iss"] = "someone-else" })),
		"no aud":         signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { delete(c, "aud") })),
		"other aud":      signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { c["aud"] = "other-api" })),
		"missing sub":    signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { delete(c, "sub") })),
		"empty sub":      signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { c["sub"] = " " })),
		"non-string sub": signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { c["sub"] = 42 })),
		"missing exp":    signRaw(t, jwt.SigningMethodEdDSA, key, header, with(func(c jwt.MapClaims) { delete(c, "exp") })),
		"not a jwt":      "not-a-jwt",
		"empty":          "",
	}
	for name, token := range invalid {
		if _, err := verifier.Verify(token); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("%s: expected ErrInvalidToken, got %v", name, err)
		}
	}
}

// TestVerifier_VerifyClaims proves the role claim is read: "user" and "admin" are kept, and a
// missing claim or any other value or type makes the token invalid instead of being read as a
// privilege.
func TestVerifier_VerifyClaims(t *testing.T) {
	signer, verifier := newPair(t)
	header := map[string]any{"typ": TokenType, "kid": KeyID(signer.PublicKey())}
	withRole := func(role any) string {
		claims := accessClaims()
		if role == nil {
			delete(claims, "role")
		} else {
			claims["role"] = role
		}
		return signRaw(t, jwt.SigningMethodEdDSA, signer.key, header, claims)
	}

	for name, tc := range map[string]struct {
		token, wantRole string
	}{
		"user role":  {withRole("user"), RoleUser},
		"admin role": {withRole("admin"), RoleAdmin},
	} {
		claims, err := verifier.VerifyClaims(tc.token)
		if err != nil || claims.UserID != "user-1" || claims.Role != tc.wantRole {
			t.Fatalf("%s: got %+v, %v; want user-1 / %s", name, claims, err, tc.wantRole)
		}
	}
	for name, role := range map[string]any{"no role claim": nil, "unknown role": "superuser", "upper case": "ADMIN", "empty": "", "non-string": true} {
		if _, err := verifier.VerifyClaims(withRole(role)); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("%s: expected ErrInvalidToken, got %v", name, err)
		}
	}

	if claims, err := verifier.VerifyBearerHeaderClaims("Bearer " + withRole("admin")); err != nil || claims.Role != RoleAdmin {
		t.Fatalf("bearer header: got %+v, %v", claims, err)
	}
	if _, err := verifier.VerifyBearerHeaderClaims("Basic abc"); !errors.Is(err, ErrMissingToken) {
		t.Fatalf("non-bearer header: expected ErrMissingToken, got %v", err)
	}
}

// TestSigner_DeriveSecret proves a derived secret is stable for one key and purpose, differs per
// purpose and per key, and is never the signing key itself.
func TestSigner_DeriveSecret(t *testing.T) {
	signer, _ := newPair(t)
	other, _ := newPair(t)
	first, err := signer.DeriveSecret("oauth-state")
	if err != nil || len(first) != 32 {
		t.Fatalf("got %d bytes, %v", len(first), err)
	}
	again, _ := signer.DeriveSecret("oauth-state")
	otherPurpose, _ := signer.DeriveSecret("something-else")
	otherKey, _ := other.DeriveSecret("oauth-state")
	if string(first) != string(again) {
		t.Fatal("derived secret is not stable")
	}
	if string(first) == string(otherPurpose) || string(first) == string(otherKey) || string(first) == string(signer.key.Seed()) {
		t.Fatal("derived secret is not separated by purpose and key")
	}
}

// TestGenerateKey_RoundTrip proves GenerateKey's values are what the signer and verifier read,
// and that the public value is the public half of the private one.
func TestGenerateKey_RoundTrip(t *testing.T) {
	private, public := GenerateKey()
	signer, err := NewSigner(private)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := base64.StdEncoding.DecodeString(public)
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil || !signer.PublicKey().Equal(parsed) {
		t.Fatalf("public value does not match the private key: %v", err)
	}
}

// TestBearerToken proves the scheme is matched case-insensitively, surrounding whitespace is
// ignored, and an empty header, another scheme or a missing token is rejected.
func TestBearerToken(t *testing.T) {
	for header, want := range map[string]string{"Bearer abc": "abc", "bearer abc": "abc", "  Bearer   abc  ": "abc"} {
		if got, ok := BearerToken(header); !ok || got != want {
			t.Fatalf("%q: got %q ok=%v", header, got, ok)
		}
	}
	for _, header := range []string{"", "Bearer", "Bearer   ", "Basic abc", "abc"} {
		if got, ok := BearerToken(header); ok {
			t.Fatalf("%q: expected rejection, got %q", header, got)
		}
	}
}

// TestVerifier_VerifyBearerHeader proves the three outcomes callers map to distinct 401 codes:
// ErrMissingToken (no / non-Bearer header), ErrTokenExpired, ErrInvalidToken - and the user ID
// on success.
func TestVerifier_VerifyBearerHeader(t *testing.T) {
	signer, verifier := newPair(t)

	if userID, err := verifier.VerifyBearerHeader("Bearer " + mustSign(t, signer, Claims{UserID: "user-1", Role: RoleUser}, time.Minute)); err != nil || userID != "user-1" {
		t.Fatalf("valid header: got %q, %v", userID, err)
	}
	for _, header := range []string{"", "Basic abc", "Bearer "} {
		if _, err := verifier.VerifyBearerHeader(header); !errors.Is(err, ErrMissingToken) {
			t.Fatalf("%q: expected ErrMissingToken, got %v", header, err)
		}
	}
	if _, err := verifier.VerifyBearerHeader("Bearer " + mustSign(t, signer, Claims{UserID: "user-1", Role: RoleUser}, -time.Minute)); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expired: expected ErrTokenExpired, got %v", err)
	}
	if _, err := verifier.VerifyBearerHeader("Bearer forged"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("forged: expected ErrInvalidToken, got %v", err)
	}
}
