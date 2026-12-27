//go:build !linux && !android

package security

// DetectFrida returns false on non-Linux/Android platforms.
func DetectFrida() bool {
	return false
}
