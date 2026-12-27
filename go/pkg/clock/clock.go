package clock

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// StateLocal indicates the clock is running on the uncorrected local system clock.
	StateLocal = "local"
	// StateOfflineCached indicates the clock restored a cached offset/floor from SQLite before relay sync.
	StateOfflineCached = "offline_cached"
	// StateSyncing indicates at least one relay sample was observed, awaiting quorum confirmation.
	StateSyncing = "syncing"
	// StateSynced indicates multi-relay Nostr consensus has been achieved.
	StateSynced = "synced"

	// MinValidUnix is 2025-01-01T00:00:00Z. Relay Date headers earlier than this are rejected.
	MinValidUnix int64 = 1735689600
	// MaxValidUnix is 2100-01-01T00:00:00Z. Relay Date headers later than this are rejected.
	MaxValidUnix int64 = 4102444800

	// LargeShiftThreshold gates large clock jumps from a single unconfirmed relay.
	LargeShiftThreshold = 5 * time.Minute
	// QuorumSpreadTolerance is the maximum spread around the median for confirming samples.
	QuorumSpreadTolerance = 60 * time.Second
	// ResubscribeShiftThreshold triggers OnLargeShift when offset changes significantly.
	ResubscribeShiftThreshold = 60 * time.Second
	// ForwardJumpGraceWindow protects TTL caches immediately after a large forward jump.
	ForwardJumpGraceWindow = 2 * time.Minute

	// BackwardJumpThreshold detects an OS wall clock jumping backward.
	BackwardJumpThreshold = -5 * time.Second
	// ForwardJumpThreshold detects an OS wall clock jumping forward or waking from sleep.
	ForwardJumpThreshold = 60 * time.Second
)

// ClockStatus is a JSON-serializable diagnostic snapshot exposed to Settings UIs.
type ClockStatus struct {
	State        string `json:"state"`
	Synced       bool   `json:"synced"`
	OffsetSec    int64  `json:"offset_sec"`
	RelayCount   int    `json:"relay_count"`
	LastSyncTS   int64  `json:"last_sync_ts"`
	JumpDetected bool   `json:"jump_detected,omitempty"`
}

type relaySample struct {
	offset     time.Duration
	observedAt time.Time
}

// Clock maintains Nostr-synced UTC time derived solely from relay HTTP Date headers.
type Clock struct {
	mu sync.RWMutex

	wallNow func() time.Time
	monoNow func() time.Duration

	state        string
	synced       bool
	offset       time.Duration
	lastSyncTS   int64
	lastKnownUTC int64

	samples map[string]relaySample

	hasAnchor  bool
	anchorWall time.Time
	anchorMono time.Duration

	jumpDetected        bool
	hasForwardJump      bool
	lastForwardJumpMono time.Duration

	onLargeShift func(oldOffset, newOffset time.Duration)
	onPersist    func(offsetSec int64, lastKnownUTC int64)
	onOSJump     func()
}

var (
	processStart = time.Now()
	defaultClock = New()
)

// New creates an isolated Clock instance using real system wall and monotonic clocks.
func New() *Clock {
	return &Clock{
		wallNow: time.Now,
		monoNow: func() time.Duration { return time.Since(processStart) },
		state:   StateLocal,
		samples: make(map[string]relaySample),
	}
}

// Default returns the process-wide Nostr application clock singleton.
func Default() *Clock {
	return defaultClock
}

// Now returns the current Nostr-synced time using the default clock.
func Now() time.Time { return defaultClock.Now() }

// Unix returns the current Nostr-synced Unix timestamp in seconds.
func Unix() int64 { return defaultClock.Unix() }

// UnixNano returns the current Nostr-synced Unix timestamp in nanoseconds.
func UnixNano() int64 { return defaultClock.UnixNano() }

// IsSynced reports whether the default clock has reached Nostr relay consensus.
func IsSynced() bool { return defaultClock.IsSynced() }

// Offset returns the current applied offset (nostrTime - systemWallTime).
func Offset() time.Duration { return defaultClock.Offset() }

// Status returns a diagnostic snapshot of the default clock.
func Status() ClockStatus { return defaultClock.Status() }

// ObserveRelayDate feeds an HTTP Date header sample from a Nostr relay handshake into the default clock.
func ObserveRelayDate(host string, relayTime time.Time, rtt time.Duration) bool {
	return defaultClock.ObserveRelayDate(host, relayTime, rtt)
}

// RestoreCached restores a persisted offline offset and high-water UTC timestamp into the default clock.
func RestoreCached(offsetSec int64, lastKnownUTC int64) {
	defaultClock.RestoreCached(offsetSec, lastKnownUTC)
}

// RecentlyJumpedForward reports whether the default clock recently jumped forward by more than ResubscribeShiftThreshold.
func RecentlyJumpedForward() bool {
	return defaultClock.RecentlyJumpedForward()
}

// CheckOSJump checks whether the OS wall clock jumped relative to monotonic time.
func CheckOSJump() bool {
	return defaultClock.CheckOSJump()
}

// SetOnLargeShift registers a callback invoked when the default clock offset shifts by >60s.
func SetOnLargeShift(fn func(oldOffset, newOffset time.Duration)) {
	defaultClock.SetOnLargeShift(fn)
}

// SetOnPersist registers a persistence hook called when the default clock reaches synced consensus.
func SetOnPersist(fn func(offsetSec int64, lastKnownUTC int64)) {
	defaultClock.SetOnPersist(fn)
}

// SetOnOSJump registers a callback invoked when an OS wall-clock jump is detected.
func SetOnOSJump(fn func()) {
	defaultClock.SetOnOSJump(fn)
}

// ResetForTest resets the default singleton to a fresh unsynced state (for unit tests only).
func ResetForTest() {
	defaultClock = New()
}

// Now returns the current corrected time: systemWallTime + offset.
func (c *Clock) Now() time.Time {
	c.mu.RLock()
	wallFn := c.wallNow
	offset := c.offset
	state := c.state
	lastKnown := c.lastKnownUTC
	c.mu.RUnlock()

	now := wallFn().Add(offset)
	if state == StateOfflineCached && lastKnown > 0 && now.Unix() < lastKnown {
		return time.Unix(lastKnown, 0).UTC()
	}
	return now
}

// Unix returns the current corrected Unix timestamp in seconds.
func (c *Clock) Unix() int64 {
	return c.Now().Unix()
}

// UnixNano returns the current corrected Unix timestamp in nanoseconds.
func (c *Clock) UnixNano() int64 {
	return c.Now().UnixNano()
}

// IsSynced reports whether multi-relay Nostr consensus has been reached.
func (c *Clock) IsSynced() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.synced
}

// Offset returns the currently applied offset relative to system wall time.
func (c *Clock) Offset() time.Duration {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.offset
}

// Status returns a diagnostic snapshot for Settings UIs.
func (c *Clock) Status() ClockStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return ClockStatus{
		State:        c.state,
		Synced:       c.synced,
		OffsetSec:    int64(c.offset.Round(time.Second) / time.Second),
		RelayCount:   len(c.samples),
		LastSyncTS:   c.lastSyncTS,
		JumpDetected: c.jumpDetected,
	}
}

// RecentlyJumpedForward reports whether a large forward clock correction happened within ForwardJumpGraceWindow.
func (c *Clock) RecentlyJumpedForward() bool {
	c.mu.RLock()
	hasJump := c.hasForwardJump
	jumpMono := c.lastForwardJumpMono
	monoFn := c.monoNow
	c.mu.RUnlock()
	if !hasJump {
		return false
	}
	elapsed := monoFn() - jumpMono
	return elapsed >= 0 && elapsed < ForwardJumpGraceWindow
}

// SetOnLargeShift registers a callback invoked outside the lock when offset shifts by > ResubscribeShiftThreshold.
func (c *Clock) SetOnLargeShift(fn func(oldOffset, newOffset time.Duration)) {
	c.mu.Lock()
	c.onLargeShift = fn
	c.mu.Unlock()
}

// SetOnPersist registers a callback invoked outside the lock when synced clock state updates.
func (c *Clock) SetOnPersist(fn func(offsetSec int64, lastKnownUTC int64)) {
	c.mu.Lock()
	c.onPersist = fn
	c.mu.Unlock()
}

// SetOnOSJump registers a callback invoked outside the lock when CheckOSJump detects a wall-clock jump.
func (c *Clock) SetOnOSJump(fn func()) {
	c.mu.Lock()
	c.onOSJump = fn
	c.mu.Unlock()
}

func normalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return ""
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil && parsedHost != "" {
		h = parsedHost
	}
	return strings.Trim(h, "[]")
}

// ObserveRelayDate records a relay HTTP Date header sample (adjusted by +rtt/2)
// and updates the median offset if quorum/sanity rules are satisfied.
// Returns true if the sample was accepted as valid.
func (c *Clock) ObserveRelayDate(host string, relayTime time.Time, rtt time.Duration) bool {
	normHost := normalizeHost(host)
	if normHost == "" || relayTime.IsZero() {
		return false
	}

	if rtt < 0 {
		rtt = 0
	}
	if rtt > 30*time.Second {
		rtt = 30 * time.Second
	}
	adjusted := relayTime.UTC().Add(rtt / 2)
	adjUnix := adjusted.Unix()
	if adjUnix < MinValidUnix || adjUnix > MaxValidUnix {
		return false
	}

	c.mu.Lock()
	sysNow := c.wallNow()
	mono := c.monoNow()
	sampleOffset := adjusted.Sub(sysNow)

	c.samples[normHost] = relaySample{
		offset:     sampleOffset,
		observedAt: sysNow,
	}

	offsets := make([]time.Duration, 0, len(c.samples))
	for _, s := range c.samples {
		offsets = append(offsets, s.offset)
	}
	sort.Slice(offsets, func(i, j int) bool { return offsets[i] < offsets[j] })

	var median time.Duration
	n := len(offsets)
	if n%2 == 1 {
		median = offsets[n/2]
	} else {
		median = (offsets[n/2-1] + offsets[n/2]) / 2
	}

	// Count how many unique relays agree with the median within QuorumSpreadTolerance.
	agreeing := 0
	for _, off := range offsets {
		if absDuration(off-median) <= QuorumSpreadTolerance {
			agreeing++
		}
	}

	oldOffset := c.offset
	delta := absDuration(median - oldOffset)
	isLargeShift := delta > LargeShiftThreshold

	applyOffset := false
	reachedQuorum := n >= 3 || (n >= 2 && agreeing >= 2)

	if isLargeShift {
		// Gate large shifts: never accept >5m jump from a single unconfirmed relay.
		if agreeing >= 2 {
			applyOffset = true
		} else {
			c.state = StateSyncing
		}
	} else {
		applyOffset = true
	}

	var largeShiftCb func(oldOffset, newOffset time.Duration)
	var persistCb func(offsetSec int64, lastKnownUTC int64)
	var newOffset time.Duration
	var persistOffsetSec int64
	var persistUTC int64

	if applyOffset {
		c.offset = median
		newOffset = median
		c.lastSyncTS = adjUnix
		if adjUnix > c.lastKnownUTC {
			c.lastKnownUTC = adjUnix
		}
		c.anchorWall = sysNow
		c.anchorMono = mono
		c.hasAnchor = true
		c.jumpDetected = false

		if reachedQuorum {
			c.synced = true
			c.state = StateSynced
			persistCb = c.onPersist
			persistOffsetSec = int64(median.Round(time.Second) / time.Second)
			persistUTC = c.lastKnownUTC
		} else {
			c.state = StateSyncing
		}

		if absDuration(newOffset-oldOffset) > ResubscribeShiftThreshold {
			if newOffset-oldOffset > ResubscribeShiftThreshold {
				c.hasForwardJump = true
				c.lastForwardJumpMono = mono
			}
			largeShiftCb = c.onLargeShift
		}
	}
	c.mu.Unlock()

	if persistCb != nil {
		persistCb(persistOffsetSec, persistUTC)
	}
	if largeShiftCb != nil {
		largeShiftCb(oldOffset, newOffset)
	}
	return true
}

// RestoreCached loads the persisted offline offset and high-water UTC timestamp from SQLite.
// It has no effect if live relay samples have already been observed.
func (c *Clock) RestoreCached(offsetSec int64, lastKnownUTC int64) {
	if lastKnownUTC < MinValidUnix || lastKnownUTC > MaxValidUnix {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.samples) > 0 || c.synced {
		return
	}

	sysNow := c.wallNow()
	mono := c.monoNow()
	sysUnix := sysNow.Unix()

	c.lastKnownUTC = lastKnownUTC
	if sysUnix < lastKnownUTC {
		floorOffset := lastKnownUTC - sysUnix
		if offsetSec > floorOffset {
			c.offset = time.Duration(offsetSec) * time.Second
		} else {
			c.offset = time.Duration(floorOffset) * time.Second
		}
		c.state = StateOfflineCached
	} else if offsetSec != 0 {
		c.offset = time.Duration(offsetSec) * time.Second
		c.state = StateOfflineCached
	}

	c.anchorWall = sysNow
	c.anchorMono = mono
	c.hasAnchor = true
}

// CheckOSJump compares elapsed OS wall time against elapsed monotonic time since the last anchor.
// If the OS wall clock jumped backward (>5s) or forward (>60s), it clears stale relay samples,
// marks jumpDetected, resets the anchor, and invokes the onOSJump callback.
func (c *Clock) CheckOSJump() bool {
	c.mu.Lock()
	if !c.hasAnchor {
		c.mu.Unlock()
		return false
	}
	sysNow := c.wallNow()
	mono := c.monoNow()

	wallDelta := sysNow.Sub(c.anchorWall)
	monoDelta := mono - c.anchorMono
	drift := wallDelta - monoDelta

	if drift >= BackwardJumpThreshold && drift <= ForwardJumpThreshold {
		c.mu.Unlock()
		return false
	}

	c.jumpDetected = true
	c.samples = make(map[string]relaySample)
	c.synced = false
	if c.state == StateSynced {
		c.state = StateSyncing
	}
	c.anchorWall = sysNow
	c.anchorMono = mono
	cb := c.onOSJump
	c.mu.Unlock()

	if cb != nil {
		cb()
	}
	return true
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
