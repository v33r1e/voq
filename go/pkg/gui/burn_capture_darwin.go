//go:build darwin && cgo && !nogui

package gui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void setMacWindowCaptureProtected(void *nsWindowPtr, int enabled) {
    if (!nsWindowPtr) {
        return;
    }
    void (^applyBlock)(void) = ^{
        @autoreleasepool {
            NSWindow *win = (__bridge NSWindow *)nsWindowPtr;
            if (!win) {
                return;
            }
            if (enabled) {
                [win setSharingType:NSWindowSharingNone];
            } else {
                [win setSharingType:NSWindowSharingReadOnly];
            }
        }
    };
    if ([NSThread isMainThread]) {
        applyBlock();
    } else {
        dispatch_async(dispatch_get_main_queue(), applyBlock);
    }
}
*/
import "C"
import "unsafe"

// setBurnCaptureProtection toggles OS-level window capture exclusion on macOS
// strictly while the burn-after-unblur viewer modal is open.
func setBurnCaptureProtection(windowPtr unsafe.Pointer, enabled bool) bool {
	if windowPtr == nil {
		return false
	}
	flag := C.int(0)
	if enabled {
		flag = 1
	}
	C.setMacWindowCaptureProtected(windowPtr, flag)
	return true
}
