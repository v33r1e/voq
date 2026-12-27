//go:build linux && cgo && !nogui

package gui

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>

static void getLinuxPrimaryWorkArea(int *outW, int *outH) {
    *outW = 0;
    *outH = 0;
    GdkDisplay *display = gdk_display_get_default();
    if (!display) return;
#if GTK_CHECK_VERSION(3, 22, 0)
    GdkMonitor *monitor = gdk_display_get_primary_monitor(display);
    if (!monitor) {
        monitor = gdk_display_get_monitor(display, 0);
    }
    if (monitor) {
        GdkRectangle rect;
        gdk_monitor_get_workarea(monitor, &rect);
        if (rect.width > 0 && rect.height > 0) {
            *outW = rect.width;
            *outH = rect.height;
            return;
        }
    }
#endif
    GdkScreen *screen = gdk_display_get_default_screen(display);
    if (screen) {
        GdkRectangle rect;
        gdk_screen_get_monitor_workarea(screen, gdk_screen_get_primary_monitor(screen), &rect);
        if (rect.width > 0 && rect.height > 0) {
            *outW = rect.width;
            *outH = rect.height;
        }
    }
}
*/
import "C"

import "os"

func init() {
	// Prevent WebKitGTK JavaScriptCore GC from overriding Go's signal 10 (SIGUSR1) on Linux ARM64/AMD64.
	if os.Getenv("JSC_SIGNAL_FOR_GC") == "" {
		_ = os.Setenv("JSC_SIGNAL_FOR_GC", "38")
	}
	// Avoid WebKitGTK DMABUF/GL crashes in headless or VM environments without hardware GL acceleration.
	if os.Getenv("WEBKIT_DISABLE_DMABUF_RENDERER") == "" {
		_ = os.Setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1")
	}
}

func primaryDisplayWorkArea() (int, int) {
	var w, h C.int
	C.getLinuxPrimaryWorkArea(&w, &h)
	return int(w), int(h)
}
