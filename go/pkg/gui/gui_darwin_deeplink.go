//go:build darwin && cgo && !nogui

package gui

import "C"

//export voqOnDarwinDeepLink
func voqOnDarwinDeepLink(uri *C.char) {
	if uri == nil {
		return
	}
	EnqueueDeepLink(C.GoString(uri))
}
