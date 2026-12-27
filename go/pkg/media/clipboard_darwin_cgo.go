//go:build darwin && cgo

package media

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa

#import <Cocoa/Cocoa.h>
#include <stdlib.h>
#include <string.h>

static unsigned char *voqReadDarwinClipboardImage(size_t *outLen) {
    *outLen = 0;
    @autoreleasepool {
        NSPasteboard *pb = [NSPasteboard generalPasteboard];
        if (!pb) return NULL;
        NSArray<NSPasteboardType> *types = [pb types];
        if (!types || [types count] == 0) return NULL;

        NSData *result = nil;

        if ([types containsObject:@"public.png"]) {
            result = [pb dataForType:@"public.png"];
        }
        if (!result && [types containsObject:@"public.jpeg"]) {
            result = [pb dataForType:@"public.jpeg"];
        }
        if (!result && [types containsObject:@"com.compuserve.gif"]) {
            result = [pb dataForType:@"com.compuserve.gif"];
        }
        if (!result && [types containsObject:@"org.webmproject.webp"]) {
            result = [pb dataForType:@"org.webmproject.webp"];
        }
        if (!result && ([types containsObject:@"public.tiff"] ||
                        [types containsObject:NSPasteboardTypeTIFF] ||
                        [types containsObject:@"public.heic"] ||
                        [types containsObject:@"public.image"] ||
                        [types containsObject:@"com.trolltech.anymime.image--jpeg"])) {
            NSImage *img = [[NSImage alloc] initWithPasteboard:pb];
            if (img) {
                NSData *tiff = [img TIFFRepresentation];
                if (tiff) {
                    NSBitmapImageRep *rep = [NSBitmapImageRep imageRepWithData:tiff];
                    if (rep) {
                        result = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
                    }
                }
            }
        }
        if (!result && [types containsObject:@"public.file-url"]) {
            NSString *urlStr = [pb stringForType:@"public.file-url"];
            if (urlStr) {
                NSURL *u = [NSURL URLWithString:urlStr];
                NSString *path = [u path];
                NSString *ext = [[path pathExtension] lowercaseString];
                if (path && ([ext isEqualToString:@"png"] || [ext isEqualToString:@"jpg"] ||
                             [ext isEqualToString:@"jpeg"] || [ext isEqualToString:@"gif"] ||
                             [ext isEqualToString:@"webp"])) {
                    result = [NSData dataWithContentsOfFile:path];
                }
            }
        }

        if (!result || [result length] == 0) return NULL;
        size_t n = (size_t)[result length];
        unsigned char *buf = (unsigned char *)malloc(n);
        if (!buf) return NULL;
        memcpy(buf, [result bytes], n);
        *outLen = n;
        return buf;
    }
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

func readDarwinClipboardImage() ([]byte, error) {
	var n C.size_t
	ptr := C.voqReadDarwinClipboardImage(&n)
	if ptr == nil || n == 0 {
		return nil, errors.New("no image in clipboard")
	}
	defer C.free(unsafe.Pointer(ptr))
	return C.GoBytes(unsafe.Pointer(ptr), C.int(n)), nil
}
