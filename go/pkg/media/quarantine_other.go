//go:build !darwin && !windows

package media

func applyOSQuarantine(path string) error {
	return nil
}
