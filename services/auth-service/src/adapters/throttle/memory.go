/**
##
## OverDrive 2026
## All Technical rights reserved
##
## memory.go - In-memory implementation of the brute-force attempt limiter.
##
*/

// Package throttle implements ports.AttemptLimiter in memory, per process.
package throttle

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"time"
)

// Policy is how much a key may fail before it is slowed down.
type Policy struct {
	// FreeAttempts is the number of attempts counted before any delay.
	FreeAttempts int
	// BaseDelay is the delay imposed by the first attempt over FreeAttempts; each further one
	// doubles it, up to MaxDelay.
	BaseDelay time.Duration
	MaxDelay  time.Duration
	// Forget drops a key that has made no attempt for this long. It must exceed MaxDelay, or a
	// key would be forgotten before its delay is served.
	Forget time.Duration
	// MaxKeys bounds the memory held. When it is reached, a new key is not tracked (its
	// attempts are allowed) until idle keys are forgotten: the other limiter (per IP, or per
	// account) still applies to it.
	MaxKeys int
}

// sweepInterval bounds how often forgotten keys are purged; it runs inside the calls, so no
// background goroutine is needed.
const sweepInterval = time.Minute

type entry struct {
	attempts    int
	last        time.Time // last counted attempt
	lockedUntil time.Time
}

// Limiter is an in-memory ports.AttemptLimiter. Keys are stored as their SHA-256, so the memory
// per key is fixed whatever the client sends (an email is attacker-chosen and up to 16 KiB).
// Its state is per process: N replicas each keep their own counts.
type Limiter struct {
	policy    Policy
	mu        sync.Mutex
	entries   map[[sha256.Size]byte]*entry
	lastSweep time.Time
	now       func() time.Time
}

// NewLimiter returns a limiter applying policy, or an error for an inconsistent policy.
func NewLimiter(policy Policy) (*Limiter, error) {
	if policy.FreeAttempts < 0 || policy.BaseDelay <= 0 || policy.MaxDelay < policy.BaseDelay ||
		policy.Forget <= policy.MaxDelay || policy.MaxKeys <= 0 {
		return nil, fmt.Errorf("throttle: inconsistent policy %+v", policy)
	}
	return &Limiter{policy: policy, entries: make(map[[sha256.Size]byte]*entry), now: time.Now}, nil
}

// Acquire counts one attempt on key and returns 0, or the remaining delay without counting.
func (l *Limiter) Acquire(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweep(now)
	id := sha256.Sum256([]byte(key))
	e := l.entries[id]
	if e != nil && now.Sub(e.last) >= l.policy.Forget {
		delete(l.entries, id)
		e = nil
	}
	if e != nil && now.Before(e.lockedUntil) {
		return e.lockedUntil.Sub(now)
	}
	if e == nil {
		if len(l.entries) >= l.policy.MaxKeys {
			return 0
		}
		e = &entry{}
		l.entries[id] = e
	}
	e.attempts++
	e.last = now
	e.lockedUntil = l.lockAfter(e)
	return 0
}

// Refund gives back one attempt, and the delay it imposed.
func (l *Limiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	id := sha256.Sum256([]byte(key))
	e := l.entries[id]
	if e == nil {
		return
	}
	e.attempts--
	if e.attempts <= 0 {
		delete(l.entries, id)
		return
	}
	e.lockedUntil = l.lockAfter(e)
}

// Reset forgets key.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, sha256.Sum256([]byte(key)))
}

// lockAfter returns the end of the delay e owes after its last attempt: none within
// FreeAttempts, then BaseDelay doubling per attempt, capped at MaxDelay.
func (l *Limiter) lockAfter(e *entry) time.Time {
	over := e.attempts - l.policy.FreeAttempts
	if over <= 0 {
		return time.Time{}
	}
	delay := l.policy.BaseDelay
	for i := 1; i < over && delay < l.policy.MaxDelay; i++ {
		delay *= 2
	}
	return e.last.Add(min(delay, l.policy.MaxDelay))
}

// sweep drops the keys idle for Forget. Callers hold l.mu.
func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.lastSweep) < sweepInterval {
		return
	}
	l.lastSweep = now
	for id, e := range l.entries {
		if now.Sub(e.last) >= l.policy.Forget {
			delete(l.entries, id)
		}
	}
}
