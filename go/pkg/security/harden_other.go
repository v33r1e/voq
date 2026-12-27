//go:build !windows

package security

// InitStartupHardening is a no-op on non-Windows platforms.
func InitStartupHardening() {}
