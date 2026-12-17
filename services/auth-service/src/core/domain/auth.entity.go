/**
##
## OverDrive 2026
## All Technical rights reserved
##
## catalog.service.go - Package ports source file for services/championship-service/src/core/ports.
##
*/

package domain

import (
	"time"

	"github.com/steebchen/prisma-client-go/runtime/types"
)

// UserRole is the access level of an account, issued in the `role` claim of its access tokens.
// Values match the UserRole enum of resources/schema.prisma.
type UserRole string

const (
	RoleUser  UserRole = "user"
	RoleAdmin UserRole = "admin"
)

type User struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	DisplayName  string `json:"displayName"`
	PasswordHash string `json:"-"` // never serialised, even by accident
	UsesOAuth    bool   `json:"usesOAuth"`
	// EmailVerified is false for a password account not confirmed yet (it cannot log in).
	EmailVerified bool           `json:"emailVerified"`
	Role          UserRole       `json:"role"`
	CreatedAt     types.DateTime `json:"createdAt"`
	UpdatedAt     types.DateTime `json:"updatedAt"`
}

type AuthSession struct {
	ID           string         `json:"id"`
	UserID       string         `json:"userID"`
	RefreshToken string         `json:"refreshToken"`
	ExpiresAt    types.DateTime `json:"expiresAt"`
	CreatedAt    types.DateTime `json:"createdAt"`
}

// SessionLifetime is the absolute lifetime of a refresh session, counted from its creation.
// Refreshing rotates the refresh token but never extends it: past this, the user logs in again.
const SessionLifetime = 90 * 24 * time.Hour

// IsExpired reports whether the session can no longer be refreshed at now: past its stored
// expiresAt, or past SessionLifetime after its creation. The second bound also ends the sessions
// created before the lifetime was absolute, whose expiresAt each refresh used to push back.
func (s AuthSession) IsExpired(now time.Time) bool {
	return !now.Before(s.ExpiresAt) || !now.Before(s.CreatedAt.Add(SessionLifetime))
}

type LoginResponse struct {
	Token        string         `json:"token"`
	SessionID    string         `json:"sessionId"`
	RefreshToken string         `json:"refreshToken"`
	ExpiresAt    types.DateTime `json:"expiresAt"`
}

type RefreshResponse struct {
	Token        string         `json:"token"`
	RefreshToken string         `json:"refreshToken"`
	ExpiresAt    types.DateTime `json:"expiresAt"`
}
