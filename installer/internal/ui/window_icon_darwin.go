//go:build cgo && darwin

package ui

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

static void neolabsSetAppIcon(const void *data, int length) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyRegular];
        NSData *pngData = [NSData dataWithBytes:data length:(NSUInteger)length];
        NSImage *img = [[NSImage alloc] initWithData:pngData];
        if (img != nil) {
            [app setApplicationIconImage:img];
        }
        [app activateIgnoringOtherApps:YES];
    }
}
*/
import "C"
import "unsafe"

func applyWindowIcon(pngBytes []byte) {
	if len(pngBytes) == 0 {
		return
	}
	C.neolabsSetAppIcon(unsafe.Pointer(&pngBytes[0]), C.int(len(pngBytes)))
}
