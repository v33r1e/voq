//go:build !android

package security

// VerifySelfAPK is a no-op on non-Android platforms.
func VerifySelfAPK() error {
	return nil
}
