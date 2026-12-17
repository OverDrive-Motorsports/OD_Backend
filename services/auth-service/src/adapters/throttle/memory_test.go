/**
##
## OverDrive 2026
## All Technical rights reserved
##
## memory_test.go - Tests of the in-memory attempt limiter.
##
*/

package throttle

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var testPolicy = Policy{FreeAttempts: 3, BaseDelay: time.Second, MaxDelay: 8 * time.Second, Forget: time.Minute, MaxKeys: 10}

// newTestLimiter returns a limiter on testPolicy (or policy) with a clock tests move by hand.
func newTestLimiter(t *testing.T, policy Policy) (*Limiter, *time.Time) {
	t.Helper()
	limiter, err := NewLimiter(policy)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	limiter.now = func() time.Time { return now }
	return limiter, &now
}

// TestLimiter_ProgressiveDelay proves FreeAttempts pass freely, then each attempt imposes a
// delay doubling from BaseDelay to MaxDelay, during which attempts are refused (and not
// counted) with the remaining time.
func TestLimiter_ProgressiveDelay(t *testing.T) {
	limiter, now := newTestLimiter(t, testPolicy)

	for i := 0; i < testPolicy.FreeAttempts; i++ {
		if wait := limiter.Acquire("k"); wait != 0 {
			t.Fatalf("free attempt %d refused for %v", i+1, wait)
		}
	}
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second} {
		if wait := limiter.Acquire("k"); wait != 0 {
			t.Fatalf("attempt after serving the delay refused for %v", wait)
		}
		if wait := limiter.Acquire("k"); wait != want {
			t.Fatalf("delay = %v, want %v", wait, want)
		}
		*now = now.Add(want / 2)
		if wait := limiter.Acquire("k"); wait != want-want/2 {
			t.Fatalf("remaining delay = %v, want %v", wait, want-want/2)
		}
		*now = now.Add(want - want/2)
	}
}

// TestLimiter_KeysAreIndependent proves one key's delay does not affect another.
func TestLimiter_KeysAreIndependent(t *testing.T) {
	limiter, _ := newTestLimiter(t, testPolicy)
	for i := 0; i <= testPolicy.FreeAttempts; i++ {
		limiter.Acquire("attacked")
	}
	if limiter.Acquire("attacked") == 0 {
		t.Fatal("attacked key not delayed")
	}
	if wait := limiter.Acquire("other"); wait != 0 {
		t.Fatalf("other key delayed %v", wait)
	}
}

// TestLimiter_RefundAndReset proves Refund gives back the last attempt and the delay it
// imposed, and Reset forgets the key.
func TestLimiter_RefundAndReset(t *testing.T) {
	limiter, _ := newTestLimiter(t, testPolicy)
	for i := 0; i <= testPolicy.FreeAttempts; i++ {
		limiter.Acquire("k")
	}
	limiter.Refund("k")
	if wait := limiter.Acquire("k"); wait != 0 {
		t.Fatalf("after a refund: delayed %v, want the delay lifted", wait)
	}
	if limiter.Acquire("k") == 0 {
		t.Fatal("the re-counted attempt should impose the delay again")
	}

	limiter.Reset("k")
	for i := 0; i < testPolicy.FreeAttempts; i++ {
		if wait := limiter.Acquire("k"); wait != 0 {
			t.Fatalf("after a reset: attempt %d delayed %v", i+1, wait)
		}
	}
	limiter.Refund("never-seen") // no panic, no entry
}

// TestLimiter_ForgetsIdleKeys proves a key idle for Forget starts over, and the sweep frees it.
func TestLimiter_ForgetsIdleKeys(t *testing.T) {
	limiter, now := newTestLimiter(t, testPolicy)
	for i := 0; i <= testPolicy.FreeAttempts; i++ {
		limiter.Acquire("k")
	}
	*now = now.Add(testPolicy.Forget)
	if wait := limiter.Acquire("k"); wait != 0 {
		t.Fatalf("idle key still delayed %v", wait)
	}

	*now = now.Add(testPolicy.Forget + sweepInterval)
	limiter.Acquire("trigger-sweep")
	if len(limiter.entries) != 1 {
		t.Fatalf("%d entries after the sweep, want only the new one", len(limiter.entries))
	}
}

// TestLimiter_MaxKeysBoundsMemory proves a full limiter tracks no new key (its attempts pass)
// while keys already tracked keep their delays.
func TestLimiter_MaxKeysBoundsMemory(t *testing.T) {
	policy := testPolicy
	policy.MaxKeys = 2
	limiter, _ := newTestLimiter(t, policy)
	for i := 0; i <= policy.FreeAttempts; i++ {
		limiter.Acquire("a")
	}
	limiter.Acquire("b")
	for i := 0; i < 10; i++ {
		if wait := limiter.Acquire("c"); wait != 0 {
			t.Fatalf("untracked key delayed %v", wait)
		}
	}
	if len(limiter.entries) != 2 || limiter.Acquire("a") == 0 {
		t.Fatalf("entries = %d, want 2 with key a still delayed", len(limiter.entries))
	}
}

// TestLimiter_ConcurrentAttemptsCannotSlipThrough proves attempts are counted atomically when
// they start: of many simultaneous attempts on one key, only FreeAttempts+1 get through (the
// last of them imposing the delay on all the others).
func TestLimiter_ConcurrentAttemptsCannotSlipThrough(t *testing.T) {
	limiter, _ := newTestLimiter(t, testPolicy)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.Acquire("k") == 0 {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != int32(testPolicy.FreeAttempts+1) {
		t.Fatalf("%d attempts allowed, want %d", got, testPolicy.FreeAttempts+1)
	}
}

// TestNewLimiter_RefusesInconsistentPolicies proves a policy that would forget a key before its
// delay is served, or has no delay or no room, is refused.
func TestNewLimiter_RefusesInconsistentPolicies(t *testing.T) {
	for name, mutate := range map[string]func(*Policy){
		"no base delay":           func(p *Policy) { p.BaseDelay = 0 },
		"max below base":          func(p *Policy) { p.MaxDelay = p.BaseDelay / 2 },
		"forget before max delay": func(p *Policy) { p.Forget = p.MaxDelay },
		"no keys":                 func(p *Policy) { p.MaxKeys = 0 },
		"negative free attempts":  func(p *Policy) { p.FreeAttempts = -1 },
	} {
		policy := testPolicy
		mutate(&policy)
		if _, err := NewLimiter(policy); err == nil {
			t.Fatalf("%s: policy accepted", name)
		}
	}
}
