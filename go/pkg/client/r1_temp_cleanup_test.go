package client

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTempCleanup_StartupRemovesOnlyOldVoqTempFiles(t *testing.T) {
	dir := t.TempDir()

	oldMedia := filepath.Join(dir, ".voq-media-old123")
	oldUpd := filepath.Join(dir, ".voq-upd-old456")
	oldUpdGz := filepath.Join(dir, ".voq-upd-gz-old789")
	freshMedia := filepath.Join(dir, ".voq-media-fresh000")
	otherFile := filepath.Join(dir, "unrelated-old.tmp")

	for _, p := range []string{oldMedia, oldUpd, oldUpdGz, freshMedia, otherFile} {
		if err := os.WriteFile(p, []byte("payload"), 0600); err != nil {
			t.Fatalf("WriteFile(%s): %v", p, err)
		}
	}

	oldTime := time.Now().Add(-35 * time.Minute)
	freshTime := time.Now().Add(-10 * time.Minute)
	for _, p := range []string{oldMedia, oldUpd, oldUpdGz, otherFile} {
		if err := os.Chtimes(p, oldTime, oldTime); err != nil {
			t.Fatalf("Chtimes(%s): %v", p, err)
		}
	}
	if err := os.Chtimes(freshMedia, freshTime, freshTime); err != nil {
		t.Fatalf("Chtimes(%s): %v", freshMedia, err)
	}

	c := &NostrClient{Running: true}
	c.SetTempCleanupDirs(dir)
	removed := c.RunStartupTempCleanup()
	if removed != 3 {
		t.Fatalf("expected 3 old VOQ temp files removed, got %d", removed)
	}

	for _, gone := range []string{oldMedia, oldUpd, oldUpdGz} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted", gone)
		}
	}
	for _, kept := range []string{freshMedia, otherFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved, got err=%v", kept, err)
		}
	}
}

func TestTempCleanup_IdleGateAndBlockingLock(t *testing.T) {
	dir := t.TempDir()
	staleFile := filepath.Join(dir, ".voq-media-stale-idle")
	if err := os.WriteFile(staleFile, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-45 * time.Minute)
	_ = os.Chtimes(staleFile, oldTime, oldTime)

	c := &NostrClient{
		Running:                  true,
		TempCleanupIdleThreshold: 1 * time.Hour,
		TempCleanupMaxFileAge:    30 * time.Minute,
	}
	c.SetTempCleanupDirs(dir)

	// Recently active user -> NOT eligible for idle cleanup.
	c.TouchUserActivity()
	if c.isIdleForTempCleanup(time.Now()) {
		t.Fatal("expected active user (<1h) to block idle cleanup")
	}

	// Simulate 65 minutes of user inactivity.
	c.lastUserActivityUnix.Store(time.Now().Add(-65 * time.Minute).Unix())
	if !c.isIdleForTempCleanup(time.Now()) {
		t.Fatal("expected >=1h idle user with no active ops to be eligible")
	}

	// Active update download blocks idle cleanup.
	c.SetUpdateDownloading(true)
	if c.isIdleForTempCleanup(time.Now()) {
		t.Fatal("expected active update download to block idle cleanup")
	}
	c.SetUpdateDownloading(false)

	// Active media download blocks idle cleanup.
	release := c.acquireTempFileOp()
	if c.isIdleForTempCleanup(time.Now()) {
		t.Fatal("expected active media download to block idle cleanup")
	}
	release()

	// Track maintenance UI lock callback transitions.
	var mu sync.Mutex
	var transitions []bool
	var activeDuringCallback atomic.Bool
	c.OnMaintenanceStateChanged = func(active bool, msg string) {
		mu.Lock()
		transitions = append(transitions, active)
		mu.Unlock()
		if active {
			activeDuringCallback.Store(c.IsTempCleanupActive())
		}
	}

	removed := c.runBlockingTempCleanup()
	if removed != 1 {
		t.Fatalf("expected 1 stale file removed, got %d", removed)
	}
	if c.IsTempCleanupActive() {
		t.Fatal("expected IsTempCleanupActive() == false after cleanup finishes")
	}
	if !activeDuringCallback.Load() {
		t.Fatal("expected IsTempCleanupActive() == true during maintenance callback")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(transitions) != 2 || !transitions[0] || transitions[1] {
		t.Fatalf("expected transitions [true, false], got %v", transitions)
	}
}

func TestTempCleanup_RandomizedSchedulerRunsWhenIdleAndStopsCleanly(t *testing.T) {
	dir := t.TempDir()
	staleFile := filepath.Join(dir, ".voq-upd-gz-sched")
	if err := os.WriteFile(staleFile, []byte("stale-gz"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-40 * time.Minute)
	_ = os.Chtimes(staleFile, oldTime, oldTime)

	c := &NostrClient{
		Running:                   true,
		modeChangeChan:            make(chan struct{}),
		TempCleanupIdleThreshold:  20 * time.Millisecond,
		TempCleanupMaxFileAge:     30 * time.Minute,
		TempCleanupWindowDuration: 40 * time.Millisecond,
		TempCleanupPollInterval:   10 * time.Millisecond,
	}
	c.SetTempCleanupDirs(dir)
	c.lastUserActivityUnix.Store(time.Now().Add(-2 * time.Hour).Unix())

	doneCh := make(chan struct{})
	var ran atomic.Bool
	c.OnMaintenanceStateChanged = func(active bool, _ string) {
		if !active {
			ran.Store(true)
		}
	}

	go func() {
		defer close(doneCh)
		c.startTempCleanupScheduler()
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !ran.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	if !ran.Load() {
		t.Fatal("expected randomized idle temp cleanup scheduler to run")
	}
	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale file to be removed by scheduler, err=%v", err)
	}

	// Stop client and verify scheduler goroutine exits promptly.
	c.mu.Lock()
	c.Running = false
	c.notifyModeChangeLocked()
	c.mu.Unlock()

	select {
	case <-doneCh:
	case <-time.After(1 * time.Second):
		t.Fatal("temp cleanup scheduler goroutine did not exit after client stop")
	}
}
