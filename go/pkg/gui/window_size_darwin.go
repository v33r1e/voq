//go:build darwin && cgo && !nogui

package gui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void getMacPrimaryWorkArea(int *outW, int *outH) {
    @autoreleasepool {
        NSScreen *screen = [NSScreen mainScreen];
        if (!screen) {
            NSArray<NSScreen *> *screens = [NSScreen screens];
            if ([screens count] > 0) {
                screen = [screens objectAtIndex:0];
            }
        }
        if (screen) {
            NSRect f = [screen visibleFrame];
            *outW = (int)f.size.width;
            *outH = (int)f.size.height;
            return;
        }
        *outW = 0;
        *outH = 0;
    }
}
*/
import "C"

func primaryDisplayWorkArea() (int, int) {
	var w, h C.int
	C.getMacPrimaryWorkArea(&w, &h)
	return int(w), int(h)
}
