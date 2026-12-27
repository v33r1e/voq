//go:build windows

package updater

import "fmt"

func spawnDetachedPOSIX(targetExecPath string, args []string) error {
	return nil
}

func applyElevatedPOSIXReplacement(targetExecPath, stagedBinaryPath, expectedSHA256 string) error {
	return fmt.Errorf("permission denied replacing %s on Windows", targetExecPath)
}
