//go:build windows

package media

import "os"

// applyOSQuarantine writes the Zone.Identifier Alternate Data Stream on Windows.
func applyOSQuarantine(path string) error {
	return os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600)
}
