//go:build darwin

package media

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// applyOSQuarantine attaches com.apple.quarantine xattr on macOS.
func applyOSQuarantine(path string) error {
	val := fmt.Sprintf("0081;%08x;VOQ;", time.Now().Unix())
	return unix.Setxattr(path, "com.apple.quarantine", []byte(val), 0)
}
