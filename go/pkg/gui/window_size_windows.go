//go:build windows

package gui

import (
	"syscall"
	"unsafe"
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

const spiGetWorkArea = 0x0030

func primaryDisplayWorkArea() (int, int) {
	user32 := syscall.NewLazyDLL("user32.dll")
	spi := user32.NewProc("SystemParametersInfoW")
	if err := spi.Find(); err != nil {
		return 0, 0
	}

	var rc winRect
	r1, _, _ := spi.Call(
		uintptr(spiGetWorkArea),
		0,
		uintptr(unsafe.Pointer(&rc)),
		0,
	)
	if r1 == 0 {
		return 0, 0
	}

	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	if w <= 0 || h <= 0 {
		return 0, 0
	}

	// Convert physical work-area pixels to logical DIPs if system DPI > 96.
	getDpi := user32.NewProc("GetDpiForSystem")
	if err := getDpi.Find(); err == nil {
		dpi, _, _ := getDpi.Call()
		if dpi > 96 && dpi <= 480 {
			w = int(int64(w) * 96 / int64(dpi))
			h = int(int64(h) * 96 / int64(dpi))
		}
	}
	return w, h
}
