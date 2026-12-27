package clock

import (
	"testing"
	"time"
)

func newTestClock(startWall time.Time) (*Clock, *time.Time, *time.Duration) {
	wall := startWall
	mono := time.Duration(0)
	c := New()
	c.wallNow = func() time.Time { return wall }
	c.monoNow = func() time.Duration { return mono }
	return c, &wall, &mono
}

func TestObserveRelayDate_SanityBounds(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	c, _, _ := newTestClock(base)

	if c.ObserveRelayDate("relay1.example", time.Date(2024, 12, 31, 23, 59, 59, 0, time.UTC), 0) {
		t.Fatal("expected pre-2025 date to be rejected")
	}
	if c.ObserveRelayDate("relay1.example", time.Date(2101, 1, 1, 0, 0, 0, 0, time.UTC), 0) {
		t.Fatal("expected post-2100 date to be rejected")
	}
	if c.Status().RelayCount != 0 {
		t.Fatalf("expected 0 samples after invalid dates, got %d", c.Status().RelayCount)
	}
}

func TestObserveRelayDate_MedianIgnoresOutlier(t *testing.T) {
	// Local clock is 10 minutes behind real time.
	realTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	localTime := realTime.Add(-10 * time.Minute)
	c, _, _ := newTestClock(localTime)

	// Relay 1 is malicious (+5 years) -> single large shift must NOT be applied.
	c.ObserveRelayDate("evil.relay:443", realTime.AddDate(5, 0, 0), 100*time.Millisecond)
	if c.IsSynced() {
		t.Fatal("single relay with large shift must not mark synced")
	}
	if c.Offset() != 0 {
		t.Fatalf("single relay with >5m shift must not move offset yet, got %v", c.Offset())
	}

	// Relay 2 and Relay 3 report realTime (+10m offset).
	c.ObserveRelayDate("honest1.relay:443", realTime, 200*time.Millisecond)
	c.ObserveRelayDate("honest2.relay:443", realTime, 200*time.Millisecond)

	if !c.IsSynced() {
		t.Fatal("expected synced status with 3 relays (2 agreeing)")
	}
	// Median of [+10m+100ms, +10m+100ms, +5y] == +10m+100ms.
	want := 10*time.Minute + 100*time.Millisecond
	if absDuration(c.Offset()-want) > time.Second {
		t.Fatalf("expected offset ~%v, got %v", want, c.Offset())
	}
	if c.Status().RelayCount != 3 {
		t.Fatalf("expected 3 unique relays, got %d", c.Status().RelayCount)
	}
}

func TestObserveRelayDate_UniqueHostDeduplicationAndLargeShiftCallback(t *testing.T) {
	realTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	localTime := realTime.Add(-20 * time.Minute)
	c, _, _ := newTestClock(localTime)

	var shifted bool
	var gotNewOffset time.Duration
	c.SetOnLargeShift(func(oldOff, newOff time.Duration) {
		shifted = true
		gotNewOffset = newOff
	})

	// Same host with different port or casing counts as ONE relay -> still gated.
	c.ObserveRelayDate("Relay.One:443", realTime, 0)
	c.ObserveRelayDate("relay.one:8443", realTime, 0)
	if c.Status().RelayCount != 1 {
		t.Fatalf("expected 1 deduplicated host, got %d", c.Status().RelayCount)
	}
	if shifted {
		t.Fatal("duplicate samples from 1 host must not trigger large shift")
	}

	// Second unique host confirms the +20m shift.
	c.ObserveRelayDate("relay.two:443", realTime, 0)
	if !shifted {
		t.Fatal("expected OnLargeShift callback to fire after quorum confirmed +20m shift")
	}
	if absDuration(gotNewOffset-20*time.Minute) > time.Second {
		t.Fatalf("expected ~20m offset, got %v", gotNewOffset)
	}
	if !c.RecentlyJumpedForward() {
		t.Fatal("expected RecentlyJumpedForward() to be true right after +20m jump")
	}
}

func TestSleepProgressionAndOSJumpDetection(t *testing.T) {
	realTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	localTime := realTime.Add(-2 * time.Hour)
	c, wall, mono := newTestClock(localTime)

	c.ObserveRelayDate("r1.example", realTime, 0)
	c.ObserveRelayDate("r2.example", realTime, 0)
	c.ObserveRelayDate("r3.example", realTime, 0)
	if !c.IsSynced() {
		t.Fatal("expected synced")
	}

	// Simulate 3 hours of laptop/Android sleep: wall advances 3h, mono pauses (+1s).
	*wall = wall.Add(3 * time.Hour)
	*mono += 1 * time.Second

	// Now() must still advance by 3h!
	got := c.Now()
	want := realTime.Add(3 * time.Hour)
	if absDuration(got.Sub(want)) > time.Second {
		t.Fatalf("expected Now()=%v after sleep, got %v", want, got)
	}

	// CheckOSJump detects wall vs mono divergence and fires callback for resync.
	jumpFired := false
	c.SetOnOSJump(func() { jumpFired = true })
	if !c.CheckOSJump() {
		t.Fatal("expected CheckOSJump to detect >60s wall/mono divergence")
	}
	if !jumpFired {
		t.Fatal("expected onOSJump callback to fire")
	}
	if c.IsSynced() {
		t.Fatal("expected IsSynced=false after OS jump until relays refresh Date")
	}

	// Re-sync with fresh relay dates after OS clock was fixed (+2h).
	*wall = want
	c.ObserveRelayDate("r1.example", want, 0)
	c.ObserveRelayDate("r2.example", want, 0)
	if absDuration(c.Offset()) > time.Second {
		t.Fatalf("expected offset ~0 after OS clock fix and resync, got %v", c.Offset())
	}

	// Test backward OS clock jump (-30s while mono advances +1s).
	jumpFired = false
	*wall = wall.Add(-30 * time.Second)
	*mono += 1 * time.Second
	if !c.CheckOSJump() {
		t.Fatal("expected CheckOSJump to detect backward OS clock jump")
	}
	if !jumpFired {
		t.Fatal("expected onOSJump callback on backward jump")
	}
}

func TestRestoreCachedOfflineFloorAndLiveSupersede(t *testing.T) {
	// Device booted offline with reset CMOS battery (year 2000).
	resetWall := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	lastKnown := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).Unix()
	c, wall, _ := newTestClock(resetWall)

	c.RestoreCached(0, lastKnown)
	if c.Status().State != StateOfflineCached {
		t.Fatalf("expected StateOfflineCached, got %s", c.Status().State)
	}
	if c.Unix() < lastKnown {
		t.Fatalf("expected offline clock >= lastKnown (%d), got %d", lastKnown, c.Unix())
	}

	// When network comes back and relays report real time, live samples supersede cache.
	realNow := time.Unix(lastKnown+3600, 0).UTC()
	*wall = realNow.Add(-5 * time.Minute)
	c.ObserveRelayDate("r1.example", realNow, 0)
	c.ObserveRelayDate("r2.example", realNow, 0)
	if !c.IsSynced() {
		t.Fatal("expected live relay samples to mark clock synced")
	}
	if absDuration(c.Now().Sub(realNow)) > time.Second {
		t.Fatalf("expected synced time ~%v, got %v", realNow, c.Now())
	}
}
