package crypto

import (
	"strings"
	"sync"
	"time"
)

const (
	DefaultTrialLimiterCapacity            = 20.0
	DefaultTrialLimiterRefillRate          = 5.0
	DefaultPerRelayTrialLimiterCapacity    = 10.0
	DefaultPerRelayTrialLimiterRefillRate  = 3.0
	DefaultTrialLimiterFailureCost         = 2.0
	DefaultTrialLimiterQuarantineThreshold = 10
	DefaultTrialLimiterQuarantineDuration  = 30 * time.Second
	DefaultTrialLimiterFailureWindow       = 60 * time.Second
	DefaultTrialLimiterStaleTTL            = 5 * time.Minute
)

type relayStats struct {
	tokens              float64
	lastRefill          time.Time
	consecutiveFailures int
	windowFailures      int
	windowStart         time.Time
	quarantinedUntil    time.Time
	lastSeen            time.Time
}

type senderStats struct {
	consecutiveFailures int
	windowFailures      int
	windowStart         time.Time
	quarantinedUntil    time.Time
	lastSeen            time.Time
}

// TrialDecryptionLimiter bounds CPU/battery usage from incoming encrypted events
// using per-relay Token Buckets under a global CPU ceiling, plus per-relay and
// per-(relay, author) failure quarantine accounting.
type TrialDecryptionLimiter struct {
	mu sync.Mutex

	capacity            float64
	refillRate          float64
	perRelayCapacity    float64
	perRelayRefillRate  float64
	failureCost         float64
	quarantineThreshold int
	quarantineDuration  time.Duration
	failureWindow       time.Duration
	staleTTL            time.Duration

	tokens      float64
	lastRefill  time.Time
	lastCleanup time.Time
	relays      map[string]*relayStats
	senders     map[string]*senderStats
	nowFn       func() time.Time
}

// NewTrialDecryptionLimiter creates a rate limiter with the specified global capacity,
// refill rate (tokens/sec), and extra token penalty on decryption failure.
func NewTrialDecryptionLimiter(capacity, refillRate, failureCost float64) *TrialDecryptionLimiter {
	if capacity <= 0 {
		capacity = DefaultTrialLimiterCapacity
	}
	if refillRate <= 0 {
		refillRate = DefaultTrialLimiterRefillRate
	}
	if failureCost < 0 {
		failureCost = DefaultTrialLimiterFailureCost
	}
	now := time.Now()
	return &TrialDecryptionLimiter{
		capacity:            capacity,
		refillRate:          refillRate,
		perRelayCapacity:    capacity,
		perRelayRefillRate:  refillRate,
		failureCost:         failureCost,
		quarantineThreshold: DefaultTrialLimiterQuarantineThreshold,
		quarantineDuration:  DefaultTrialLimiterQuarantineDuration,
		failureWindow:       DefaultTrialLimiterFailureWindow,
		staleTTL:            DefaultTrialLimiterStaleTTL,
		tokens:              capacity,
		lastRefill:          now,
		lastCleanup:         now,
		relays:              make(map[string]*relayStats),
		senders:             make(map[string]*senderStats),
		nowFn:               time.Now,
	}
}

// NewDefaultTrialDecryptionLimiter creates a limiter with production defaults
// (capacity=20, refill=5.0 tokens/sec, failureCost=2.0).
func NewDefaultTrialDecryptionLimiter() *TrialDecryptionLimiter {
	return NewTrialDecryptionLimiter(
		DefaultTrialLimiterCapacity,
		DefaultTrialLimiterRefillRate,
		DefaultTrialLimiterFailureCost,
	)
}

// SetPerRelayPolicy configures per-relay token bucket capacity and refill rate
// beneath the global ceiling so one noisy relay cannot exhaust the global pool.
func (l *TrialDecryptionLimiter) SetPerRelayPolicy(capacity, refillRate float64) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if capacity > 0 {
		l.perRelayCapacity = capacity
		for _, st := range l.relays {
			if st.tokens > capacity {
				st.tokens = capacity
			}
		}
	}
	if refillRate > 0 {
		l.perRelayRefillRate = refillRate
	}
}

// SetQuarantinePolicy overrides the per-relay failure quarantine threshold, duration, and window.
func (l *TrialDecryptionLimiter) SetQuarantinePolicy(threshold int, duration, window time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if threshold > 0 {
		l.quarantineThreshold = threshold
	}
	if duration > 0 {
		l.quarantineDuration = duration
	}
	if window > 0 {
		l.failureWindow = window
	}
}

// SetNowFunc overrides the clock source (primarily for deterministic unit tests)
// and aligns internal refill/cleanup timestamps to the new clock.
func (l *TrialDecryptionLimiter) SetNowFunc(fn func() time.Time) {
	if l == nil || fn == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.nowFn = fn
	now := fn()
	l.lastRefill = now
	l.lastCleanup = now
	for _, st := range l.relays {
		st.lastRefill = now
	}
}

func (l *TrialDecryptionLimiter) now() time.Time {
	if l != nil && l.nowFn != nil {
		return l.nowFn()
	}
	return time.Now()
}

func normalizeRelayKey(relayURL string) string {
	if relayURL == "" {
		return "_local"
	}
	return relayURL
}

func normalizeSenderKey(relayURL, authorPK string) string {
	return normalizeRelayKey(relayURL) + "\x00" + strings.ToLower(strings.TrimSpace(authorPK))
}

func (l *TrialDecryptionLimiter) refillLocked(now time.Time) {
	if now.After(l.lastRefill) {
		elapsed := now.Sub(l.lastRefill).Seconds()
		l.tokens += elapsed * l.refillRate
		if l.tokens > l.capacity {
			l.tokens = l.capacity
		}
		l.lastRefill = now
	}
}

func (l *TrialDecryptionLimiter) refillRelayLocked(st *relayStats, now time.Time) {
	if now.After(st.lastRefill) {
		elapsed := now.Sub(st.lastRefill).Seconds()
		st.tokens += elapsed * l.perRelayRefillRate
		if st.tokens > l.perRelayCapacity {
			st.tokens = l.perRelayCapacity
		}
		st.lastRefill = now
	}
}

func (l *TrialDecryptionLimiter) cleanupStaleLocked(now time.Time) {
	if l.staleTTL <= 0 || now.Sub(l.lastCleanup) < l.staleTTL {
		return
	}
	for k, st := range l.relays {
		if now.Sub(st.lastSeen) > l.staleTTL && now.After(st.quarantinedUntil) {
			delete(l.relays, k)
		}
	}
	for k, st := range l.senders {
		if now.Sub(st.lastSeen) > l.staleTTL && now.After(st.quarantinedUntil) {
			delete(l.senders, k)
		}
	}
	l.lastCleanup = now
}

func (l *TrialDecryptionLimiter) getOrCreateRelayLocked(relayURL string, now time.Time) *relayStats {
	key := normalizeRelayKey(relayURL)
	st, ok := l.relays[key]
	if !ok {
		st = &relayStats{
			tokens:      l.perRelayCapacity,
			lastRefill:  now,
			windowStart: now,
			lastSeen:    now,
		}
		l.relays[key] = st
	}
	st.lastSeen = now
	return st
}

func (l *TrialDecryptionLimiter) getOrCreateSenderLocked(relayURL, authorPK string, now time.Time) *senderStats {
	key := normalizeSenderKey(relayURL, authorPK)
	st, ok := l.senders[key]
	if !ok {
		st = &senderStats{
			windowStart: now,
			lastSeen:    now,
		}
		l.senders[key] = st
	}
	st.lastSeen = now
	return st
}

// Allow checks whether 1 trial decryption token can be acquired for relayURL.
func (l *TrialDecryptionLimiter) Allow(relayURL string) bool {
	return l.Acquire(relayURL, 1.0)
}

// Acquire attempts to consume tokens from both the per-relay bucket and global ceiling
// if relayURL is not quarantined.
func (l *TrialDecryptionLimiter) Acquire(relayURL string, tokens float64) bool {
	if l == nil {
		return true
	}
	if tokens <= 0 {
		return true
	}

	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	l.cleanupStaleLocked(now)
	st := l.getOrCreateRelayLocked(relayURL, now)
	if !st.quarantinedUntil.IsZero() && now.Before(st.quarantinedUntil) {
		return false
	}

	l.refillLocked(now)
	l.refillRelayLocked(st, now)
	if l.tokens < tokens || st.tokens < tokens {
		return false
	}
	l.tokens -= tokens
	st.tokens -= tokens
	return true
}

// AllowFor checks whether 1 trial decryption token can be acquired for (relayURL, authorPK)
// without tripping relay-wide quarantine for other authors on a shared relay.
func (l *TrialDecryptionLimiter) AllowFor(relayURL, authorPK string) bool {
	return l.AcquireFor(relayURL, authorPK, 1.0)
}

// AcquireFor attempts to consume tokens from the per-relay bucket and global ceiling
// while checking quarantine only for the specific (relayURL, authorPK) pair.
func (l *TrialDecryptionLimiter) AcquireFor(relayURL, authorPK string, tokens float64) bool {
	if l == nil {
		return true
	}
	if strings.TrimSpace(authorPK) == "" {
		return l.Acquire(relayURL, tokens)
	}
	if tokens <= 0 {
		return true
	}

	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	l.cleanupStaleLocked(now)
	st := l.getOrCreateRelayLocked(relayURL, now)
	sst := l.getOrCreateSenderLocked(relayURL, authorPK, now)
	if !sst.quarantinedUntil.IsZero() && now.Before(sst.quarantinedUntil) {
		return false
	}

	l.refillLocked(now)
	l.refillRelayLocked(st, now)
	if l.tokens < tokens || st.tokens < tokens {
		return false
	}
	l.tokens -= tokens
	st.tokens -= tokens
	return true
}

// RecordFailure deducts the adaptive failure penalty and quarantines rogue relays exceeding the threshold.
func (l *TrialDecryptionLimiter) RecordFailure(relayURL string) {
	if l == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	l.refillLocked(now)
	l.tokens -= l.failureCost
	if l.tokens < 0 {
		l.tokens = 0
	}

	st := l.getOrCreateRelayLocked(relayURL, now)
	l.refillRelayLocked(st, now)
	st.tokens -= l.failureCost
	if st.tokens < 0 {
		st.tokens = 0
	}
	if now.Sub(st.windowStart) > l.failureWindow {
		st.windowStart = now
		st.windowFailures = 0
	}
	st.consecutiveFailures++
	st.windowFailures++

	if st.consecutiveFailures >= l.quarantineThreshold || st.windowFailures >= l.quarantineThreshold {
		st.quarantinedUntil = now.Add(l.quarantineDuration)
	}
}

// RecordFailureFor deducts the adaptive failure penalty and quarantines only (relayURL, authorPK)
// so a single spammer on a shared relay does not block legitimate peers on that relay.
func (l *TrialDecryptionLimiter) RecordFailureFor(relayURL, authorPK string) {
	if l == nil {
		return
	}
	if strings.TrimSpace(authorPK) == "" {
		l.RecordFailure(relayURL)
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	l.refillLocked(now)
	l.tokens -= l.failureCost
	if l.tokens < 0 {
		l.tokens = 0
	}

	st := l.getOrCreateRelayLocked(relayURL, now)
	l.refillRelayLocked(st, now)
	st.tokens -= l.failureCost
	if st.tokens < 0 {
		st.tokens = 0
	}

	sst := l.getOrCreateSenderLocked(relayURL, authorPK, now)
	if now.Sub(sst.windowStart) > l.failureWindow {
		sst.windowStart = now
		sst.windowFailures = 0
	}
	sst.consecutiveFailures++
	sst.windowFailures++

	if sst.consecutiveFailures >= l.quarantineThreshold || sst.windowFailures >= l.quarantineThreshold {
		sst.quarantinedUntil = now.Add(l.quarantineDuration)
	}
}

// RecordSuccess resets the consecutive failure streak for relayURL.
func (l *TrialDecryptionLimiter) RecordSuccess(relayURL string) {
	if l == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	st := l.getOrCreateRelayLocked(relayURL, now)
	st.consecutiveFailures = 0
}

// RecordSuccessFor resets the consecutive failure streak for (relayURL, authorPK).
func (l *TrialDecryptionLimiter) RecordSuccessFor(relayURL, authorPK string) {
	if l == nil {
		return
	}
	if strings.TrimSpace(authorPK) == "" {
		l.RecordSuccess(relayURL)
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	sst := l.getOrCreateSenderLocked(relayURL, authorPK, now)
	sst.consecutiveFailures = 0
}

// IsQuarantined reports whether relayURL is currently in temporary decryption quarantine.
func (l *TrialDecryptionLimiter) IsQuarantined(relayURL string) bool {
	if l == nil {
		return false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	st, ok := l.relays[normalizeRelayKey(relayURL)]
	if !ok {
		return false
	}
	return !st.quarantinedUntil.IsZero() && now.Before(st.quarantinedUntil)
}

// IsQuarantinedFor reports whether (relayURL, authorPK) is currently in temporary quarantine.
func (l *TrialDecryptionLimiter) IsQuarantinedFor(relayURL, authorPK string) bool {
	if l == nil {
		return false
	}
	if strings.TrimSpace(authorPK) == "" {
		return l.IsQuarantined(relayURL)
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	sst, ok := l.senders[normalizeSenderKey(relayURL, authorPK)]
	if !ok {
		return false
	}
	return !sst.quarantinedUntil.IsZero() && now.Before(sst.quarantinedUntil)
}

// Stats returns the current available tokens (after refill) and number of tracked relays.
func (l *TrialDecryptionLimiter) Stats() (availableTokens float64, trackedRelays int) {
	if l == nil {
		return 0, 0
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refillLocked(now)
	return l.tokens, len(l.relays)
}
