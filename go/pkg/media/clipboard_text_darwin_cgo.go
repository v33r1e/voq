//go:build darwin && cgo

package media

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include <string.h>

static char *voqReadDarwinClipboardText(size_t *outLen) {
    *outLen = 0;
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return NULL;
        NSString *str = [pb stringForType:NSPasteboardTypeString];
        if (!str) return NULL;
        NSData *utf8 = [str dataUsingEncoding:NSUTF8StringEncoding];
        if (!utf8 || [utf8 length] == 0) return NULL;
        size_t n = (size_t)[utf8 length];
        char *buf = (char *)malloc(n);
        if (!buf) return NULL;
        memcpy(buf, [utf8 bytes], n);
        *outLen = n;
        return buf;
    }
}

static int voqWriteDarwinClipboardText(const char *data, size_t len) {
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return 0;
        NSString *str = @"";
        if (data && len > 0) {
            str = [[[NSString alloc] initWithBytes:data length:len encoding:NSUTF8StringEncoding] autorelease];
            if (!str) return 0;
        }
        [pb clearContents];
        BOOL ok = [pb setString:str forType:NSPasteboardTypeString];
        return ok ? 1 : 0;
    }
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

func readSystemClipboardText() (string, error) {
	var n C.size_t
	ptr := C.voqReadDarwinClipboardText(&n)
	if ptr == nil || n == 0 {
		return "", nil
	}
	defer C.free(unsafe.Pointer(ptr))
	return C.GoStringN(ptr, C.int(n)), nil
}

func writeSystemClipboardText(text string) error {
	var cPtr *C.char
	var cLen C.size_t
	if len(text) > 0 {
		b := []byte(text)
		cPtr = (*C.char)(unsafe.Pointer(&b[0]))
		cLen = C.size_t(len(b))
	}
	if C.voqWriteDarwinClipboardText(cPtr, cLen) == 0 {
		return errors.New("failed to write text to macOS pasteboard")
	}
	return nil
}
