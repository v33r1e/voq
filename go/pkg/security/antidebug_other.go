//go:build !darwin && !linux && !android && !windows

package security

// EnableAntiDebug is a no-op on unsupported platforms.
func EnableAntiDebug() {}

// IsDebuggerAttached returns false on unsupported platforms.
func IsDebuggerAttached() bool { return false }
