/**
##
## OverDrive 2026
## All Technical rights reserved
##
## authjwt.go - Signs (auth-service) and verifies (every consumer) the users' access tokens.
##
*/

// Package authjwt is the single implementation of the users' access tokens: auth-service signs
// them with its Ed25519 private key (Signer), and every component that authenticates end users
// (auth-service itself, the gateway and user-data-service) verifies them with the matching
// public key (Verifier). Only auth-service holds the private key, so a consumer can check a token
// but never mint one; a fix to this security-critical path lands everywhere at once.
package authjwt

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Fixed values every access token carries and every consumer checks, so a token signed for
// something else (another issuer, another audience, or another kind of token such as the OAuth
// state) is never accepted as an access token.
const (
	// Issuer is the `iss` claim: the service that signed the token.
	Issuer = "overdrive-auth"
	// Audience is the `aud` claim: the API the token grants access to.
	Audience = "overdrive-api"
	// TokenType is the `typ` header of an access token (RFC 9068).
	TokenType = "at+jwt"
)

var (
	// ErrInvalidToken covers every rejection except expiry: malformed token, bad signature,
	// unknown key, unexpected algorithm, type, issuer or audience, missing or empty `sub` claim.
	ErrInvalidToken = errors.New("invalid token")
	// ErrTokenExpired is returned for an otherwise valid token past its `exp` claim, so callers
	// can tell the client to refresh rather than to log in again.
	ErrTokenExpired = errors.New("token expired")
	// ErrMissingToken is returned by VerifyBearerHeader when the header is absent, uses
	// another scheme than Bearer, or carries no token.
	ErrMissingToken = errors.New("missing bearer token")
	// ErrMissingKey is returned when no key is configured.
	ErrMissingKey = errors.New("key is required")
	// ErrInvalidKey is returned for a configured value that is not an Ed25519 key of the
	// expected kind (private for NewSigner, public for NewVerifier).
	ErrInvalidKey = errors.New("not an Ed25519 key")
)

// Roles carried by the `role` claim of an access token, which every token has; any other value
// (or none) is rejected as invalid.
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// Claims is what a verified access token says about its holder.
type Claims struct {
	UserID string
	Role   string
}

// KeyID is the `kid` of a public key: a short digest of it, so a verifier holding several keys
// (during a rotation) picks the right one, and the same key always gets the same ID.
func KeyID(publicKey ed25519.PublicKey) string {
	sum := sha256.Sum256(publicKey)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

// Signer issues access tokens. Only auth-service builds one.
type Signer struct {
	key   ed25519.PrivateKey
	keyID string
}

// NewSigner parses an Ed25519 private key: PKCS #8, either PEM or the base64 of the DER on one
// line (what GenerateKey returns, convenient in an env file).
func NewSigner(privateKey string) (*Signer, error) {
	ders, err := decodeKeys(privateKey, "PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	if len(ders) != 1 {
		return nil, fmt.Errorf("%w: exactly one private key expected, got %d", ErrInvalidKey, len(ders))
	}
	parsed, err := x509.ParsePKCS8PrivateKey(ders[0])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidKey, err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: private key is a %T", ErrInvalidKey, parsed)
	}
	return &Signer{key: key, keyID: KeyID(key.Public().(ed25519.PublicKey))}, nil
}

// PublicKey returns the public half of the signing key, for a Verifier.
func (s *Signer) PublicKey() ed25519.PublicKey {
	return s.key.Public().(ed25519.PublicKey)
}

// Sign returns an access token for claims, issued at now and valid for ttl.
func (s *Signer) Sign(claims Claims, now time.Time, ttl time.Duration) (string, error) {
	if strings.TrimSpace(claims.UserID) == "" {
		return "", errors.New("access token needs a user ID")
	}
	if claims.Role != RoleUser && claims.Role != RoleAdmin {
		return "", fmt.Errorf("access token role %q is unknown", claims.Role)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss":  Issuer,
		"aud":  Audience,
		"sub":  claims.UserID,
		"role": claims.Role,
		"iat":  now.Unix(),
		"exp":  now.Add(ttl).Unix(),
	})
	token.Header["typ"] = TokenType
	token.Header["kid"] = s.keyID
	return token.SignedString(s.key)
}

// DeriveSecret returns a 32-byte key derived from the private key for the given purpose (HKDF-
// SHA256). auth-service uses it for secrets that must differ from the access-token key but be
// the same on every replica, such as the key of the OAuth state, without one more setting.
func (s *Signer) DeriveSecret(purpose string) ([]byte, error) {
	return hkdf.Key(sha256.New, s.key.Seed(), nil, "overdrive/authjwt/"+purpose, 32)
}

// Verifier checks access tokens against one or more public keys.
type Verifier struct {
	keys map[string]ed25519.PublicKey
}

// NewVerifier parses Ed25519 public keys (PKIX): PEM blocks, or base64 DER values separated by
// commas. Several keys are accepted for a rotation: tokens signed with any of them verify.
func NewVerifier(publicKeys string) (*Verifier, error) {
	ders, err := decodeKeys(publicKeys, "PUBLIC KEY")
	if err != nil {
		return nil, err
	}
	keys := make([]ed25519.PublicKey, 0, len(ders))
	for _, der := range ders {
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidKey, err)
		}
		key, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, fmt.Errorf("%w: public key is a %T", ErrInvalidKey, parsed)
		}
		keys = append(keys, key)
	}
	return NewVerifierFromKeys(keys...)
}

// NewVerifierFromKeys builds a verifier from parsed public keys (auth-service passes its
// Signer's own).
func NewVerifierFromKeys(keys ...ed25519.PublicKey) (*Verifier, error) {
	if len(keys) == 0 {
		return nil, ErrMissingKey
	}
	byID := make(map[string]ed25519.PublicKey, len(keys))
	for _, key := range keys {
		if len(key) != ed25519.PublicKeySize {
			return nil, ErrInvalidKey
		}
		byID[KeyID(key)] = key
	}
	return &Verifier{keys: byID}, nil
}

// Verify validates the token like VerifyClaims and returns the authenticated user ID.
func (v *Verifier) Verify(tokenString string) (string, error) {
	claims, err := v.VerifyClaims(tokenString)
	if err != nil {
		return "", err
	}
	return claims.UserID, nil
}

// VerifyClaims validates the token: EdDSA signature by one of the verifier's keys (picked by
// `kid`; any other algorithm, including `none` and HS256, is rejected), `typ` header at+jwt,
// `iss`, `aud`, expiry, non-empty `sub`, and returns the user ID and role. A missing or unknown
// role makes the token invalid, so a typo can never be read as a privilege.
func (v *Verifier) VerifyClaims(tokenString string) (Claims, error) {
	mapClaims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(tokenString, mapClaims, v.keyFor,
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(Issuer),
		jwt.WithAudience(Audience),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return Claims{}, ErrTokenExpired
		}
		return Claims{}, ErrInvalidToken
	}
	userID, ok := mapClaims["sub"].(string)
	if !ok || strings.TrimSpace(userID) == "" {
		return Claims{}, ErrInvalidToken
	}
	role, _ := mapClaims["role"].(string)
	if role != RoleUser && role != RoleAdmin {
		return Claims{}, ErrInvalidToken
	}
	return Claims{UserID: userID, Role: role}, nil
}

// keyFor returns the public key named by the token's `kid`, once its `typ` says it is an access
// token. Run before the signature and the claims are checked.
func (v *Verifier) keyFor(token *jwt.Token) (any, error) {
	if typ, _ := token.Header["typ"].(string); !strings.EqualFold(typ, TokenType) && !strings.EqualFold(typ, "application/"+TokenType) {
		return nil, errors.New("not an access token")
	}
	kid, _ := token.Header["kid"].(string)
	key, ok := v.keys[kid]
	if !ok {
		return nil, errors.New("unknown key")
	}
	return key, nil
}

// BearerToken extracts the token from an `Authorization: Bearer <token>` header value
// (scheme matched case-insensitively). ok is false when the header is empty, uses another
// scheme, or carries no token.
func BearerToken(header string) (token string, ok bool) {
	scheme, value, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	value = strings.TrimSpace(value)
	return value, value != ""
}

// VerifyBearerHeader extracts the token from an `Authorization` header value and verifies it.
// The error is ErrMissingToken, ErrTokenExpired or ErrInvalidToken, so every caller (gateway,
// services) answers the same 401 code for the same situation.
func (v *Verifier) VerifyBearerHeader(header string) (string, error) {
	claims, err := v.VerifyBearerHeaderClaims(header)
	if err != nil {
		return "", err
	}
	return claims.UserID, nil
}

// VerifyBearerHeaderClaims is VerifyBearerHeader returning the token's claims (role included).
func (v *Verifier) VerifyBearerHeaderClaims(header string) (Claims, error) {
	token, ok := BearerToken(header)
	if !ok {
		return Claims{}, ErrMissingToken
	}
	return v.VerifyClaims(token)
}

// GenerateKey returns a new key pair, each as the base64 of its DER on one line: the value of
// AUTH_JWT_PRIVATE_KEY (auth-service only) and of AUTH_JWT_PUBLIC_KEY (gateway, user-data-service).
func GenerateKey() (privateKey string, publicKey string) {
	// None of these can fail: crypto/rand never returns an error (it aborts the process
	// instead), and an Ed25519 key always marshals.
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	privateDER, _ := x509.MarshalPKCS8PrivateKey(private)
	publicDER, _ := x509.MarshalPKIXPublicKey(public)
	return base64.StdEncoding.EncodeToString(privateDER), base64.StdEncoding.EncodeToString(publicDER)
}

// decodeKeys returns the DER of every key in value: its PEM blocks of the given type when it
// is PEM, otherwise its comma-separated base64 values.
func decodeKeys(value string, pemType string) ([][]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, ErrMissingKey
	}
	var ders [][]byte
	if strings.Contains(value, "-----BEGIN") {
		rest := []byte(value)
		for {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != pemType {
				return nil, fmt.Errorf("%w: PEM block %q, want %q", ErrInvalidKey, block.Type, pemType)
			}
			ders = append(ders, block.Bytes)
		}
		if len(ders) == 0 || strings.TrimSpace(string(rest)) != "" {
			return nil, fmt.Errorf("%w: unreadable PEM", ErrInvalidKey)
		}
		return ders, nil
	}
	{
		for _, part := range strings.Split(value, ",") {
			der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(part))
			if err != nil {
				return nil, fmt.Errorf("%w: not base64: %w", ErrInvalidKey, err)
			}
			ders = append(ders, der)
		}
	}
	return ders, nil
}
