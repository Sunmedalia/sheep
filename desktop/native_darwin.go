//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

static void sheepSetDockBadge(const char *label) {
	@autoreleasepool {
		NSString *str = label ? [NSString stringWithUTF8String:label] : @"";
		dispatch_async(dispatch_get_main_queue(), ^{
			[[NSApp dockTile] setBadgeLabel:str];
		});
	}
}

static void sheepSetAppearance(int isLight) {
	dispatch_async(dispatch_get_main_queue(), ^{
		@autoreleasepool {
			NSAppearanceName name = isLight ? NSAppearanceNameAqua : NSAppearanceNameDarkAqua;
			NSAppearance *appearance = [NSAppearance appearanceNamed:name];
			if (appearance) {
				[NSApp setAppearance:appearance];
			}
		}
	});
}
*/
import "C"
import (
	"os/exec"
	"strconv"
	"unsafe"
)

func setDockBadge(count int) {
	var text string
	if count > 99 {
		text = "99+"
	} else if count > 0 {
		text = strconv.Itoa(count)
	}
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	C.sheepSetDockBadge(cs)
}

func setNativeAppearance(isLight bool) {
	flag := C.int(0)
	if isLight {
		flag = 1
	}
	C.sheepSetAppearance(flag)
}

func revealInFinder(path string) error {
	cmd := exec.Command("open", "-R", path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
