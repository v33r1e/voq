package client

import (
	"crypto/rand"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/p2pfile"
)

const (
	// DefaultTempCleanupIdleThreshold requires at least 1 hour of user inactivity
	// before running scheduled blocking temporary-file cleanup.
	DefaultTempCleanupIdleThreshold = 1 * time.Hour
	// DefaultTempCleanupMaxFileAge removes orphaned .voq-media-*, .voq-upd-*, and
	// .voq-upd-gz-* temporary files older than 30 minutes.
	DefaultTempCleanupMaxFileAge = 30 * time.Minute
	// DefaultTempCleanupWindowDuration splits each 24-hour day into two 12-hour windows,
	// picking one cryptographically random cleanup slot per window (2x/day).
	DefaultTempCleanupWindowDuration = 12 * time.Hour
	// DefaultTempCleanupPollInterval checks for idle eligibility once per minute
	// after the random slot time has arrived.
	DefaultTempCleanupPollInterval = 1 * time.Minute
)

// TouchUserActivity records the current time as the latest user interaction so
// idle-triggered temporary-file cleanup does not interrupt active sessions.
func (c *NostrClient) TouchUserActivity() {
	if c == nil {
		return
	}
	c.lastUserActivityUnix.Store(time.Now().Unix())
}

// IsTempCleanupActive reports whether a blocking temporary-file cleanup pass is
// currently executing.
func (c *NostrClient) IsTempCleanupActive() bool {
	if c == nil {
		return false
	}
	return c.tempCleanupActive.Load()
}

// SetTempCleanupDirs registers additional directories (e.g. cacheDir, updatesDir)
// to scan alongside os.TempDir() during startup and idle temporary-file cleanup.
func (c *NostrClient) SetTempCleanupDirs(dirs ...string) {
	if c == nil {
		return
	}
	c.tempCleanupDirsMu.Lock()
	defer c.tempCleanupDirsMu.Unlock()
	seen := make(map[string]bool, len(c.tempCleanupDirs)+len(dirs))
	for _, existing := range c.tempCleanupDirs {
		seen[existing] = true
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			c.tempCleanupDirs = append(c.tempCleanupDirs, clean)
		}
	}
}

func (c *NostrClient) collectTempCleanupDirs() []string {
	dirs := []string{os.TempDir()}
	if c == nil {
		return dirs
	}
	c.tempCleanupDirsMu.RLock()
	dirs = append(dirs, c.tempCleanupDirs...)
	c.tempCleanupDirsMu.RUnlock()

	if c.Storage != nil && c.Storage.DataDir != "" {
		dirs = append(dirs,
			c.Storage.DataDir,
			filepath.Join(c.Storage.DataDir, "updates"),
		)
	}
	return dirs
}

func (c *NostrClient) tempCleanupIdleThreshold() time.Duration {
	if c != nil && c.TempCleanupIdleThreshold > 0 {
		return c.TempCleanupIdleThreshold
	}
	return DefaultTempCleanupIdleThreshold
}

func (c *NostrClient) tempCleanupMaxAge() time.Duration {
	if c != nil && c.TempCleanupMaxFileAge > 0 {
		return c.TempCleanupMaxFileAge
	}
	return DefaultTempCleanupMaxFileAge
}

func (c *NostrClient) tempCleanupWindowDuration() time.Duration {
	if c != nil && c.TempCleanupWindowDuration > 0 {
		return c.TempCleanupWindowDuration
	}
	return DefaultTempCleanupWindowDuration
}

func (c *NostrClient) tempCleanupPollInterval() time.Duration {
	if c != nil && c.TempCleanupPollInterval > 0 {
		return c.TempCleanupPollInterval
	}
	return DefaultTempCleanupPollInterval
}

// acquireTempFileOp acquires a shared read lock against blocking temp-file cleanup
// and increments the active media download counter. Callers must invoke the returned
// release function via defer.
func (c *NostrClient) acquireTempFileOp() func() {
	if c == nil {
		return func() {}
	}
	c.tempCleanupMu.RLock()
	c.activeMediaDownloads.Add(1)
	return func() {
		c.activeMediaDownloads.Add(-1)
		c.tempCleanupMu.RUnlock()
	}
}

// RunStartupTempCleanup synchronously removes orphaned VOQ temporary files older than
// the configured max age (default 30 minutes) during client initialization.
func (c *NostrClient) RunStartupTempCleanup() int {
	if c == nil {
		return 0
	}
	c.tempCleanupMu.Lock()
	removed := media.CleanupStaleTempFiles(c.collectTempCleanupDirs(), c.tempCleanupMaxAge())
	c.tempCleanupMu.Unlock()
	if removed > 0 {
		logger.Log("TEMP_CLEANUP", "Startup cleanup removed %d stale temporary file(s)", removed)
	}
	return removed
}

func (c *NostrClient) isIdleForTempCleanup(now time.Time) bool {
	if c == nil {
		return false
	}
	if c.IsUpdateDownloading() || c.activeMediaDownloads.Load() > 0 {
		return false
	}
	lastAct := c.lastUserActivityUnix.Load()
	if lastAct > 0 && now.Sub(time.Unix(lastAct, 0)) < c.tempCleanupIdleThreshold() {
		return false
	}

	c.mu.RLock()
	hasActiveCall := c.ActiveCall != nil && c.ActiveCall.Running
	hasActiveTransfer := false
	for _, tr := range c.TransfersList {
		if tr != nil && tr.Status == p2pfile.StatusTransferring {
			hasActiveTransfer = true
			break
		}
	}
	c.mu.RUnlock()

	return !hasActiveCall && !hasActiveTransfer
}

// runBlockingTempCleanup notifies UI to temporarily block user interactions,
// acquires the exclusive tempCleanupMu lock (waiting for any in-flight temp-file
// operations and blocking new ones), removes stale temp files older than maxAge,
// and releases the lock + UI block.
func (c *NostrClient) runBlockingTempCleanup() int {
	if c == nil {
		return 0
	}
	c.tempCleanupActive.Store(true)
	cb := c.OnMaintenanceStateChanged
	if cb != nil {
		cb(true, "🧹 Cleaning temporary files...")
	}
	defer func() {
		c.tempCleanupActive.Store(false)
		if cb != nil {
			cb(false, "")
		}
	}()

	c.tempCleanupMu.Lock()
	defer c.tempCleanupMu.Unlock()

	removed := media.CleanupStaleTempFiles(c.collectTempCleanupDirs(), c.tempCleanupMaxAge())
	logger.Log("TEMP_CLEANUP", "Idle blocking cleanup finished: removed=%d", removed)
	return removed
}

func randomDurationInWindow(window time.Duration) time.Duration {
	if window <= 1 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(window)))
	if err != nil {
		return window / 2
	}
	return time.Duration(n.Int64())
}

// startTempCleanupScheduler runs two randomized cleanup windows per 24 hours (one per
// 12-hour window). When each random slot arrives, it waits until the client is idle
// (>= 1 hour since last user activity and no active calls/transfers/downloads) before
// performing a short blocking cleanup pass.
func (c *NostrClient) startTempCleanupScheduler() {
	if c == nil {
		return
	}
	for c.IsRunning() {
		window := c.tempCleanupWindowDuration()
		offset := randomDurationInWindow(window)
		windowEnd := time.Now().Add(window)

		// 1. Wait until the random slot inside the current 12-hour window.
		if !c.sleepUntilOrStop(offset) {
			return
		}

		// 2. Wait until the application has been idle for >= 1 hour and has no active ops.
		poll := c.tempCleanupPollInterval()
		for c.IsRunning() && !c.isIdleForTempCleanup(time.Now()) {
			if !c.sleepUntilOrStop(poll) {
				return
			}
		}
		if !c.IsRunning() {
			return
		}

		// 3. Execute blocking cleanup pass.
		c.runBlockingTempCleanup()

		// 4. Sleep for the remainder of the current 12-hour window so we run at most 2x/day.
		if remaining := time.Until(windowEnd); remaining > 0 {
			if !c.sleepUntilOrStop(remaining) {
				return
			}
		}
	}
}

func (c *NostrClient) sleepUntilOrStop(d time.Duration) bool {
	if d <= 0 {
		return c.IsRunning()
	}
	deadline := time.Now().Add(d)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return c.IsRunning()
		}
		c.mu.Lock()
		if !c.Running {
			c.mu.Unlock()
			return false
		}
		if c.modeChangeChan == nil {
			c.modeChangeChan = make(chan struct{})
		}
		mCh := c.modeChangeChan
		c.mu.Unlock()

		timer := time.NewTimer(remaining)
		select {
		case <-mCh:
			timer.Stop()
			if !c.IsRunning() {
				return false
			}
		case <-timer.C:
			return c.IsRunning()
		}
	}
}
