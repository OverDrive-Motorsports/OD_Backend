/**
##
## OverDrive 2026
## All Technical rights reserved
##
## attempt.limiter.go - Port of the brute-force attempt limiter.
##
*/

package ports

import "time"

// AttemptLimiter counts the attempts made on a key (an email, a session, a client IP) and
// imposes a growing delay once a key has made too many. An attempt is counted as failed when it
// starts, so that concurrent attempts cannot all slip in before the first failure is recorded;
// the caller gives it back when it turns out not to be a failure.
type AttemptLimiter interface {
	// Acquire counts one attempt on key and returns 0, or, when key is still serving a delay,
	// returns how long remains and counts nothing.
	Acquire(key string) time.Duration
	// Refund gives back one attempt counted by Acquire (it succeeded, or failed through no fault
	// of the client), lifting the delay that attempt imposed.
	Refund(key string)
	// Reset forgets key entirely (e.g. a successful login on the account).
	Reset(key string)
}
