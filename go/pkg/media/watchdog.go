package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"nostr_bbs/pkg/tor"
)

// ErrTransferStalled is returned when a streaming upload or download makes zero byte progress
// within the active StallWatchdog window (e.g., due to ~16 KiB per-TCP-flow DPI throttling).
var ErrTransferStalled = errors.New("transfer stalled: no bytes transferred within inactivity watchdog window")

var (
	// StallTimeoutDirect is the inactivity watchdog timeout for direct clearnet transfers.
	StallTimeoutDirect = 15 * time.Second
	// StallTimeoutTor is the inactivity watchdog timeout for Tor SOCKS5 transfers.
	StallTimeoutTor = 35 * time.Second
)

// EffectiveStallTimeout returns the active inactivity stall timeout for the given TorManager.
func EffectiveStallTimeout(torMgr *tor.TorManager) time.Duration {
	if torMgr != nil && (torMgr.IsActive() || torMgr.IsStrictTorOnly()) {
		if StallTimeoutTor > 0 {
			return StallTimeoutTor
		}
		return 35 * time.Second
	}
	if StallTimeoutDirect > 0 {
		return StallTimeoutDirect
	}
	return 15 * time.Second
}

// StallWatchdog cancels a transfer context and closes an optional underlying io.Closer
// when no bytes progress within the configured inactivity timeout.
type StallWatchdog struct {
	timeout time.Duration
	cancel  context.CancelFunc
	onStall func()

	mu      sync.Mutex
	timer   *time.Timer
	closer  io.Closer
	stopped bool
	tripped atomic.Bool
}

// NewStallWatchdog creates and arms an inactivity watchdog timer.
// Callers MUST call Stop() when the transfer completes to release timer resources.
func NewStallWatchdog(timeout time.Duration, cancel context.CancelFunc, onStall func()) *StallWatchdog {
	w := &StallWatchdog{
		timeout: timeout,
		cancel:  cancel,
		onStall: onStall,
	}
	if timeout > 0 {
		w.timer = time.AfterFunc(timeout, func() {
			w.mu.Lock()
			if w.stopped {
				w.mu.Unlock()
				return
			}
			w.tripped.Store(true)
			closer := w.closer
			w.mu.Unlock()
			if w.cancel != nil {
				w.cancel()
			}
			if closer != nil {
				_ = closer.Close()
			}
			if w.onStall != nil {
				w.onStall()
			}
		})
	}
	return w
}

// SetCloser registers an io.Closer (such as resp.Body or net.Conn) to close if the watchdog trips.
func (w *StallWatchdog) SetCloser(c io.Closer) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.closer = c
	tripped := w.tripped.Load()
	w.mu.Unlock()
	if tripped && c != nil {
		_ = c.Close()
	}
}

// Reset refreshes the watchdog deadline after observing forward byte progress.
func (w *StallWatchdog) Reset() {
	if w == nil || w.timeout <= 0 {
		return
	}
	w.mu.Lock()
	if !w.stopped && !w.tripped.Load() && w.timer != nil {
		w.timer.Reset(w.timeout)
	}
	w.mu.Unlock()
}

// Stop disarms the watchdog timer. Safe to call multiple times.
func (w *StallWatchdog) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
}

// Tripped reports whether the watchdog fired due to inactivity.
func (w *StallWatchdog) Tripped() bool {
	if w == nil {
		return false
	}
	return w.tripped.Load()
}

// WrapReader wraps r so every non-zero Read resets the watchdog and errors after tripping wrap ErrTransferStalled.
func (w *StallWatchdog) WrapReader(r io.Reader) io.Reader {
	if w == nil {
		return r
	}
	return &stallWatchdogReader{r: r, w: w}
}

// WrapWriter wraps wtr so every non-zero Write resets the watchdog and errors after tripping wrap ErrTransferStalled.
func (w *StallWatchdog) WrapWriter(wtr io.Writer) io.Writer {
	if w == nil {
		return wtr
	}
	return &stallWatchdogWriter{wtr: wtr, w: w}
}

type stallWatchdogReader struct {
	r io.Reader
	w *StallWatchdog
}

func (sr *stallWatchdogReader) Read(p []byte) (int, error) {
	n, err := sr.r.Read(p)
	if n > 0 {
		sr.w.Reset()
	}
	if err != nil && err != io.EOF && sr.w.Tripped() {
		return n, fmt.Errorf("%w: %v", ErrTransferStalled, err)
	}
	return n, err
}

type stallWatchdogWriter struct {
	wtr io.Writer
	w   *StallWatchdog
}

func (sw *stallWatchdogWriter) Write(p []byte) (int, error) {
	n, err := sw.wtr.Write(p)
	if n > 0 {
		sw.w.Reset()
	}
	if err != nil && sw.w.Tripped() {
		return n, fmt.Errorf("%w: %v", ErrTransferStalled, err)
	}
	return n, err
}
