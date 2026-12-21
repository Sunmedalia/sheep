//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#include <stdlib.h>

static void dodoSetDockBadge(const char *label) {
	NSString *str = label ? [NSString stringWithUTF8String:label] : @"";
	dispatch_async(dispatch_get_main_queue(), ^{
		[[NSApp dockTile] setBadgeLabel:str];
	});
}

static void dodoSetAppearance(int isLight) {
	dispatch_async(dispatch_get_main_queue(), ^{
		NSAppearanceName name = isLight ? NSAppearanceNameAqua : NSAppearanceNameDarkAqua;
		NSAppearance *appearance = [NSAppearance appearanceNamed:name];
		if (appearance) {
			[NSApp setAppearance:appearance];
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
	C.dodoSetDockBadge(cs)
}

func setNativeAppearance(isLight bool) {
	flag := C.int(0)
	if isLight {
		flag = 1
	}
	C.dodoSetAppearance(flag)
}

func revealInFinder(path string) error {
	return exec.Command("open", "-R", path).Start()
}
