//go:build (!windows && !darwin && !linux) || (!windows && (!cgo || nogui))

package gui

func primaryDisplayWorkArea() (int, int) {
	return 0, 0
}
