/**
##
## OverDrive 2026
## All Technical rights reserved
##
## auth_entity_test.go - Unit tests for the auth domain entities.
##
*/

package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestUser_PasswordHashNeverSerialised proves a User marshalled to JSON - by a future endpoint
// or a log line - never contains its password hash, neither the field nor the value.
func TestUser_PasswordHashNeverSerialised(t *testing.T) {
	const hash = "$2a$10$abcdefghijklmnopqrstuuABCDEFGHIJKLMNOPQRSTUVWXYZ012"
	raw, err := json.Marshal(User{ID: "user-1", Email: "a@a.fr", PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(body, hash) || strings.Contains(strings.ToLower(body), "password") {
		t.Fatalf("password hash leaked into JSON: %s", body)
	}
	if !strings.Contains(body, `"id":"user-1"`) {
		t.Fatalf("expected the other fields to be serialised: %s", body)
	}
}

// TestAuthSession_IsExpired proves a session expires at its stored expiresAt, and also at
// SessionLifetime after its creation whatever expiresAt says (rows extended by the former
// sliding refresh), with both bounds exclusive of the instant itself.
func TestAuthSession_IsExpired(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	absolute := created.Add(SessionLifetime)
	cases := []struct {
		name    string
		session AuthSession
		now     time.Time
		want    bool
	}{
		{"fresh", AuthSession{CreatedAt: created, ExpiresAt: absolute}, created.Add(time.Hour), false},
		{"one instant before expiresAt", AuthSession{CreatedAt: created, ExpiresAt: absolute}, absolute.Add(-time.Nanosecond), false},
		{"at expiresAt", AuthSession{CreatedAt: created, ExpiresAt: absolute}, absolute, true},
		{"past expiresAt", AuthSession{CreatedAt: created, ExpiresAt: absolute}, absolute.Add(time.Hour), true},
		{"stored expiresAt beyond the absolute lifetime", AuthSession{CreatedAt: created, ExpiresAt: absolute.Add(30 * 24 * time.Hour)}, absolute.Add(time.Hour), true},
		{"stored expiresAt sooner than the lifetime", AuthSession{CreatedAt: created, ExpiresAt: created.Add(time.Hour)}, created.Add(2 * time.Hour), true},
		{"zero session", AuthSession{}, created, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.session.IsExpired(tc.now); got != tc.want {
				t.Fatalf("IsExpired = %v, want %v", got, tc.want)
			}
		})
	}
}
