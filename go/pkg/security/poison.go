package security

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"sync/atomic"
	"time"

	"nostr_bbs/pkg/models"
)

const (
	DiagFlagDebugger  uint32 = 1 << 0
	DiagFlagFrida     uint32 = 1 << 1
	DiagFlagAPKTamper uint32 = 1 << 2
)

var diagMask atomic.Uint32

// DiagnosticMask returns the numeric bitflag of unambiguous runtime protection triggers.
func DiagnosticMask() uint32 {
	return diagMask.Load()
}

// EvaluateRuntimeIntegrity checks unambiguous tamper/debug/Frida indicators in prod builds.
// Returns the updated diagnostic bitmask (always 0 in test builds).
func EvaluateRuntimeIntegrity() uint32 {
	if models.BuildChannel == "test" {
		return 0
	}
	var mask uint32
	if IsDebuggerAttached() {
		mask |= DiagFlagDebugger
	}
	if DetectFrida() {
		mask |= DiagFlagFrida
	}
	if err := VerifySelfAPK(); err != nil {
		mask |= DiagFlagAPKTamper
	}
	if mask != 0 {
		diagMask.Or(mask)
	}
	return diagMask.Load()
}

// RunProtectionWatchdog runs periodic unambiguous checks in prod builds and invokes
// onDisrupt after a randomized delay (20..90s) if tampering is confirmed.
func RunProtectionWatchdog(ctx context.Context, onDisrupt func()) {
	if models.BuildChannel == "test" || onDisrupt == nil {
		return
	}
	go func() {
		if mask := EvaluateRuntimeIntegrity(); mask != 0 {
			scheduleDelayedDisruption(ctx, onDisrupt)
			return
		}
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if mask := EvaluateRuntimeIntegrity(); mask != 0 {
					scheduleDelayedDisruption(ctx, onDisrupt)
					return
				}
			}
		}
	}()
}

func scheduleDelayedDisruption(ctx context.Context, onDisrupt func()) {
	delay := randomDelaySeconds(20, 90)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		onDisrupt()
	}
}

func randomDelaySeconds(minSec, maxSec int) time.Duration {
	if maxSec <= minSec {
		return time.Duration(minSec) * time.Second
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Duration(minSec) * time.Second
	}
	span := uint32(maxSec - minSec + 1)
	sec := minSec + int(binary.LittleEndian.Uint32(b[:])%span)
	return time.Duration(sec) * time.Second
}
