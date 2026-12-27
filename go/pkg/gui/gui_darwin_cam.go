//go:build darwin && cgo && !nogui

package gui

/*
extern int startMacCameraC();
extern void stopMacCameraC();
*/
import "C"

import (
	"fmt"
	"sync"
	"unsafe"

	"nostr_bbs/pkg/client"
)

var (
	macCamOpMu   sync.Mutex
	macCamMu     sync.RWMutex
	macCamClient *client.NostrClient
)

//export goOnMacCameraFrame
func goOnMacCameraFrame(yPtr unsafe.Pointer, w, h, stride C.int) {
	if yPtr == nil || w <= 0 || h <= 0 || stride <= 0 {
		return
	}
	macCamMu.RLock()
	c := macCamClient
	macCamMu.RUnlock()
	if c == nil {
		return
	}
	n := int(stride) * int(h)
	buf := C.GoBytes(yPtr, C.int(n))
	c.PushASCIICameraFrame(buf, int(w), int(h), int(stride))
}

func startNativeCamera(c *client.NostrClient) error {
	macCamOpMu.Lock()
	defer macCamOpMu.Unlock()

	macCamMu.Lock()
	macCamClient = c
	macCamMu.Unlock()

	rc := C.startMacCameraC()
	if rc == -2 {
		macCamMu.Lock()
		macCamClient = nil
		macCamMu.Unlock()
		return fmt.Errorf("macOS camera access denied (allow in System Settings -> Privacy & Security -> Camera)")
	}
	if rc != 0 {
		macCamMu.Lock()
		macCamClient = nil
		macCamMu.Unlock()
		return fmt.Errorf("macOS camera not found or unavailable")
	}
	return nil
}

func stopNativeCamera() {
	macCamOpMu.Lock()
	defer macCamOpMu.Unlock()

	C.stopMacCameraC()
	macCamMu.Lock()
	macCamClient = nil
	macCamMu.Unlock()
}
