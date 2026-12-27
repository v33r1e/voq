package crypto

import (
	"sync"
	"testing"
	"time"
)

func TestTrialDecryptionLimiterBurstAndRefill(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewDefaultTrialDecryptionLimiter()
	lim.SetNowFunc(func() time.Time { return now })

	// Consume full initial burst of 20 tokens
	for i := 0; i < 20; i++ {
		if !lim.Allow("wss://relay.good") {
			t.Fatalf("expected token %d within initial capacity to succeed", i)
		}
	}
	if lim.Allow("wss://relay.good") {
		t.Fatalf("expected 21st immediate request to be rejected")
	}

	// Advance 1 second -> 5.0 tokens refilled
	now = now.Add(1 * time.Second)
	for i := 0; i < 5; i++ {
		if !lim.Allow("wss://relay.good") {
			t.Fatalf("expected refilled token %d to succeed", i)
		}
	}
	if lim.Allow("wss://relay.good") {
		t.Fatalf("expected 6th request after 1s refill to fail")
	}

	// Advance 10 seconds -> capped at capacity 20
	now = now.Add(10 * time.Second)
	avail, _ := lim.Stats()
	if avail != DefaultTrialLimiterCapacity {
		t.Fatalf("expected capped capacity %.1f, got %.1f", DefaultTrialLimiterCapacity, avail)
	}
}

func TestTrialDecryptionLimiterConcurrentAcquire(t *testing.T) {
	lim := NewTrialDecryptionLimiter(10, 0.001, 2.0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0

	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if lim.Acquire("wss://relay.concurrent", 1.0) {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if allowed != 10 {
		t.Fatalf("expected exactly 10 concurrent acquisitions, got %d", allowed)
	}
}

func TestTrialDecryptionLimiterPenaltyAndQuarantine(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewDefaultTrialDecryptionLimiter()
	lim.SetNowFunc(func() time.Time { return now })
	lim.SetQuarantinePolicy(10, 30*time.Second, 60*time.Second)

	rogue := "wss://relay.rogue"
	good := "wss://relay.good"

	// 9 failures: penalty deducts 2.0 tokens each (18 tokens), not yet quarantined
	for i := 0; i < 9; i++ {
		lim.RecordFailure(rogue)
	}
	if lim.IsQuarantined(rogue) {
		t.Fatalf("relay should not be quarantined before 10th failure")
	}
	avail, _ := lim.Stats()
	if avail != 2.0 {
		t.Fatalf("expected 2.0 remaining tokens after 9 failures, got %.1f", avail)
	}

	// 10th failure triggers 30s quarantine on rogue relay
	lim.RecordFailure(rogue)
	if !lim.IsQuarantined(rogue) {
		t.Fatalf("expected rogue relay to be quarantined after 10 failures")
	}

	// Refill global bucket after 5s; rogue is still quarantined while good relay works
	now = now.Add(5 * time.Second)
	if lim.Allow(rogue) {
		t.Fatalf("quarantined rogue relay must be rejected")
	}
	if !lim.Allow(good) {
		t.Fatalf("healthy relay should still be allowed")
	}

	// After 30s quarantine expires, rogue relay is allowed again; RecordSuccess resets streak
	now = now.Add(26 * time.Second)
	if lim.IsQuarantined(rogue) {
		t.Fatalf("expected quarantine to expire after 30s")
	}
	if !lim.Allow(rogue) {
		t.Fatalf("expected rogue relay to be allowed after quarantine expiry")
	}
	lim.RecordSuccess(rogue)

	// Stale cleanup test
	now = now.Add(6 * time.Minute)
	_ = lim.Allow(good)
	_, tracked := lim.Stats()
	if tracked != 1 {
		t.Fatalf("expected stale rogue entry to be evicted, tracked=%d", tracked)
	}
}

func TestTrialDecryptionLimiterPerRelayIsolation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewDefaultTrialDecryptionLimiter()
	lim.SetPerRelayPolicy(DefaultPerRelayTrialLimiterCapacity, DefaultPerRelayTrialLimiterRefillRate)
	lim.SetNowFunc(func() time.Time { return now })

	rogue := "wss://relay.noisy"
	good := "wss://relay.healthy"

	// Rogue relay can only consume its per-relay cap (10), leaving 10 in the global pool (20).
	for i := 0; i < 10; i++ {
		if !lim.Allow(rogue) {
			t.Fatalf("expected rogue token %d within per-relay cap to succeed", i)
		}
	}
	if lim.Allow(rogue) {
		t.Fatalf("expected 11th immediate request from rogue relay to be capped by per-relay bucket")
	}

	// Healthy relay must still be able to consume its own 10 tokens from the remaining global pool.
	for i := 0; i < 10; i++ {
		if !lim.Allow(good) {
			t.Fatalf("expected healthy relay token %d to succeed despite rogue relay exhaustion", i)
		}
	}
}

func TestTrialDecryptionLimiterScopedAuthorQuarantine(t *testing.T) {
	now := time.Unix(1700000000, 0)
	lim := NewDefaultTrialDecryptionLimiter()
	lim.SetPerRelayPolicy(DefaultPerRelayTrialLimiterCapacity, DefaultPerRelayTrialLimiterRefillRate)
	lim.SetNowFunc(func() time.Time { return now })
	lim.SetQuarantinePolicy(10, 30*time.Second, 60*time.Second)

	sharedRelay := "wss://relay.public"
	spammer := "aaaa1111"
	legitPeer := "bbbb2222"

	for i := 0; i < 10; i++ {
		lim.RecordFailureFor(sharedRelay, spammer)
	}
	if !lim.IsQuarantinedFor(sharedRelay, spammer) {
		t.Fatalf("expected spammer on shared relay to be quarantined")
	}
	if lim.IsQuarantinedFor(sharedRelay, legitPeer) {
		t.Fatalf("legitimate peer on shared relay must not be quarantined")
	}
	if lim.IsQuarantined(sharedRelay) {
		t.Fatalf("shared relay itself must not be quarantined by a single fixed-author spammer")
	}

	// Refill tokens; spammer remains blocked while legitPeer on same relay succeeds.
	now = now.Add(5 * time.Second)
	if lim.AllowFor(sharedRelay, spammer) {
		t.Fatalf("quarantined spammer must be rejected")
	}
	if !lim.AllowFor(sharedRelay, legitPeer) {
		t.Fatalf("legitimate peer on shared relay must be allowed")
	}

	// RecordSuccessFor resets consecutive failure streak for legitPeer.
	lim.RecordSuccessFor(sharedRelay, legitPeer)
}
