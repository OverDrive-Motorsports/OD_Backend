/**
##
## OverDrive 2026
## All Technical rights reserved
##
## throttle.go - Brute-force throttling errors and the client IP carried in a request context.
##
*/

package domain

import (
	"context"
	"fmt"
	"time"
)

// TooManyAttemptsError is returned by the throttled Login, Refresh and Logout when the account
// (email or session) or the client IP has failed too often: the attempt is refused without
// being checked, and may be retried after RetryAfter.
type TooManyAttemptsError struct {
	RetryAfter time.Duration
}

func (e *TooManyAttemptsError) Error() string {
	return fmt.Sprintf("too many failed attempts, retry after %s", e.RetryAfter)
}

type clientIPKey struct{}

// WithClientIP returns ctx carrying the IP of the client the request comes from.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

// ClientIPFrom returns the client IP set by WithClientIP, or "" when there is none.
func ClientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}
