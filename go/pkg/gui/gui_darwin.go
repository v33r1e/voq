//go:build darwin && cgo && !nogui

package gui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework WebKit -framework AVFoundation -framework CoreMedia -framework CoreVideo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <AVFoundation/AVFoundation.h>
#import <CoreMedia/CoreMedia.h>
#import <CoreVideo/CoreVideo.h>
#include <stdint.h>
#include <stdlib.h>

extern void goOnMacCameraFrame(const void *y, int w, int h, int stride);

@interface MacASCIICamDelegate : NSObject <AVCaptureVideoDataOutputSampleBufferDelegate>
@property (nonatomic, assign) int64_t lastFrameMs;
@end

@implementation MacASCIICamDelegate
- (void)captureOutput:(AVCaptureOutput *)output
didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer
       fromConnection:(AVCaptureConnection *)connection {
    int64_t nowMs = (int64_t)([[NSDate date] timeIntervalSince1970] * 1000.0);
    if (nowMs - self.lastFrameMs < 115) return;
    self.lastFrameMs = nowMs;

    CVImageBufferRef imgBuf = CMSampleBufferGetImageBuffer(sampleBuffer);
    if (!imgBuf) return;
    CVPixelBufferLockBaseAddress(imgBuf, kCVPixelBufferLock_ReadOnly);
    size_t w = CVPixelBufferGetWidthOfPlane(imgBuf, 0);
    size_t h = CVPixelBufferGetHeightOfPlane(imgBuf, 0);
    size_t stride = CVPixelBufferGetBytesPerRowOfPlane(imgBuf, 0);
    const uint8_t *base = (const uint8_t *)CVPixelBufferGetBaseAddressOfPlane(imgBuf, 0);
    if (base && w > 0 && h > 0) {
        // Mirror horizontally (selfie convention) into a compact w*h buffer
        uint8_t *mirrored = (uint8_t *)malloc(w * h);
        if (mirrored) {
            for (size_t row = 0; row < h; row++) {
                const uint8_t *src = base + row * stride;
                uint8_t *dst = mirrored + row * w;
                for (size_t col = 0; col < w; col++) {
                    dst[col] = src[w - 1 - col];
                }
            }
            goOnMacCameraFrame(mirrored, (int)w, (int)h, (int)w);
            free(mirrored);
        }
    }
    CVPixelBufferUnlockBaseAddress(imgBuf, kCVPixelBufferLock_ReadOnly);
}
@end

static AVCaptureSession *gMacCamSession = nil;
static MacASCIICamDelegate *gMacCamDelegate = nil;
static dispatch_queue_t gMacCamQueue = nil;

void stopMacCameraC() {
    if (gMacCamSession) {
        [gMacCamSession stopRunning];
        gMacCamSession = nil;
    }
    gMacCamDelegate = nil;
}

int startMacCameraC() {
    @autoreleasepool {
        if (gMacCamSession && [gMacCamSession isRunning]) return 0;

        AVAuthorizationStatus st = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
        if (st == AVAuthorizationStatusDenied || st == AVAuthorizationStatusRestricted) {
            return -2;
        }

        AVCaptureDevice *dev = [AVCaptureDevice defaultDeviceWithMediaType:AVMediaTypeVideo];
        if (!dev) return -1;

        NSError *err = nil;
        AVCaptureDeviceInput *input = [AVCaptureDeviceInput deviceInputWithDevice:dev error:&err];
        if (!input || err) return -1;

        AVCaptureSession *session = [[AVCaptureSession alloc] init];
        if ([session canSetSessionPreset:AVCaptureSessionPreset352x288]) {
            session.sessionPreset = AVCaptureSessionPreset352x288;
        } else if ([session canSetSessionPreset:AVCaptureSessionPresetLow]) {
            session.sessionPreset = AVCaptureSessionPresetLow;
        }
        if (![session canAddInput:input]) return -1;
        [session addInput:input];

        AVCaptureVideoDataOutput *output = [[AVCaptureVideoDataOutput alloc] init];
        output.videoSettings = @{
            (NSString *)kCVPixelBufferPixelFormatTypeKey: @(kCVPixelFormatType_420YpCbCr8BiPlanarFullRange)
        };
        output.alwaysDiscardsLateVideoFrames = YES;

        if (!gMacCamQueue) {
            gMacCamQueue = dispatch_queue_create("io.github.v33r1e.voq.maccam", DISPATCH_QUEUE_SERIAL);
        }
        MacASCIICamDelegate *del = [[MacASCIICamDelegate alloc] init];
        [output setSampleBufferDelegate:del queue:gMacCamQueue];
        if (![session canAddOutput:output]) return -1;
        [session addOutput:output];

        gMacCamDelegate = del;
        gMacCamSession = session;
        [session startRunning];
        return 0;
    }
}

extern void voqOnDarwinDeepLink(const char *uri);

@interface VOQDeepLinkHandler : NSObject
- (void)handleGetURLEvent:(NSAppleEventDescriptor *)event withReplyEvent:(NSAppleEventDescriptor *)replyEvent;
@end

@implementation VOQDeepLinkHandler
- (void)handleGetURLEvent:(NSAppleEventDescriptor *)event withReplyEvent:(NSAppleEventDescriptor *)replyEvent {
    @autoreleasepool {
        NSAppleEventDescriptor *desc = [event paramDescriptorForKeyword:keyDirectObject];
        NSString *urlStr = [desc stringValue];
        if (urlStr && [urlStr length] > 0) {
            dispatch_async(dispatch_get_main_queue(), ^{
                [[NSApplication sharedApplication] activateIgnoringOtherApps:YES];
            });
            voqOnDarwinDeepLink([urlStr UTF8String]);
        }
    }
}
@end

static VOQDeepLinkHandler *gMacDeepLinkHandler = nil;

static void registerMacDeepLinkHandler() {
    @autoreleasepool {
        if (!gMacDeepLinkHandler) {
            gMacDeepLinkHandler = [[VOQDeepLinkHandler alloc] init];
        }
        [[NSAppleEventManager sharedAppleEventManager]
            setEventHandler:gMacDeepLinkHandler
            andSelector:@selector(handleGetURLEvent:withReplyEvent:)
            forEventClass:kInternetEventClass
            andEventID:kAEGetURL];
    }
}

static void setupMacAppMenu() {
    @autoreleasepool {
        registerMacDeepLinkHandler();
        NSApplication *app = [NSApplication sharedApplication];
        NSMenu *mainMenu = [app mainMenu];
        if (!mainMenu) {
            mainMenu = [[NSMenu alloc] init];
            [app setMainMenu:mainMenu];
        }

        if ([[mainMenu itemArray] count] == 0) {
            NSMenuItem *appMenuItem = [[NSMenuItem alloc] init];
            [mainMenu addItem:appMenuItem];
            NSMenu *appMenu = [[NSMenu alloc] initWithTitle:@"VOQ"];
            [appMenuItem setSubmenu:appMenu];
            [appMenu addItemWithTitle:@"Hide VOQ" action:@selector(hide:) keyEquivalent:@"h"];
            [appMenu addItem:[NSMenuItem separatorItem]];
            [appMenu addItemWithTitle:@"Quit VOQ" action:@selector(terminate:) keyEquivalent:@"q"];
        }

        // Remove Edit menu if present
        NSMutableArray *toRemove = [NSMutableArray array];
        for (NSMenuItem *item in [mainMenu itemArray]) {
            if ([[item title] isEqualToString:@"Edit"] || [[[item submenu] title] isEqualToString:@"Edit"]) {
                [toRemove addObject:item];
            }
        }
        for (NSMenuItem *item in toRemove) {
            [mainMenu removeItem:item];
        }
    }
}
*/
import "C"
import "unsafe"

func initMacMenu() {
	C.setupMacAppMenu()
}

func initMacWebview(windowPtr unsafe.Pointer) {
	// Native Cocoa setup
	C.registerMacDeepLinkHandler()
}
