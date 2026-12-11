//go:build darwin && cgo

package tray

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#import <dispatch/dispatch.h>
#include <stdlib.h>
#include <string.h>

extern void byspaceTrayAction(int action);
extern void byspaceTrayOpenURL(char *url);

static NSStatusItem *gStatusItem = nil;
static NSMenuItem *gVersionItem = nil;
static NSMenuItem *gDaemonItem = nil;
static NSMenuItem *gUpdateItem = nil;

static void handleOpen(id self, SEL _cmd, id sender) {
	byspaceTrayAction(1);
}

static void handleRestart(id self, SEL _cmd, id sender) {
	byspaceTrayAction(2);
}

static void handleCheck(id self, SEL _cmd, id sender) {
	byspaceTrayAction(3);
}

static void handleQuit(id self, SEL _cmd, id sender) {
	byspaceTrayAction(4);
}

static void handleOpenURLs(id self, SEL _cmd, NSApplication *app, NSArray<NSURL *> *urls) {
	for (NSURL *u in urls) {
		NSString *s = [u absoluteString];
		if (s != nil) {
			byspaceTrayOpenURL((char *)[s UTF8String]);
		}
	}
}

static id createTrayDelegate(void) {
	Class cls = objc_getClass("BySpaceTrayDelegate");
	if (cls == nil) {
		cls = objc_allocateClassPair([NSObject class], "BySpaceTrayDelegate", 0);
		class_addMethod(cls, @selector(onOpen:), (IMP)handleOpen, "v@:@");
		class_addMethod(cls, @selector(onRestart:), (IMP)handleRestart, "v@:@");
		class_addMethod(cls, @selector(onCheck:), (IMP)handleCheck, "v@:@");
		class_addMethod(cls, @selector(onQuit:), (IMP)handleQuit, "v@:@");
		class_addMethod(cls, @selector(application:openURLs:), (IMP)handleOpenURLs, "v@:@@");
		objc_registerClassPair(cls);
	}
	return [[cls alloc] init];
}

static void byspaceTrayUpdate(const char *daemonLabel, const char *updateLabel) {
	NSString *dStr = daemonLabel ? [NSString stringWithUTF8String:daemonLabel] : @"";
	NSString *uStr = updateLabel ? [NSString stringWithUTF8String:updateLabel] : @"";
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gDaemonItem != nil && dStr != nil) {
			[gDaemonItem setTitle:dStr];
		}
		if (gUpdateItem != nil) {
			if ([uStr length] == 0) {
				[gUpdateItem setHidden:YES];
			} else {
				[gUpdateItem setTitle:uStr];
				[gUpdateItem setHidden:NO];
			}
		}
	});
}

static void byspaceTrayStop(void) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gStatusItem != nil) {
			[[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
			gStatusItem = nil;
		}
		[NSApp stop:nil];
		NSEvent *ev = [NSEvent otherEventWithType:NSEventTypeApplicationDefined
		                                 location:NSMakePoint(0, 0)
		                            modifierFlags:0
		                                timestamp:0
		                             windowNumber:0
		                                  context:nil
		                                  subtype:0
		                                    data1:0
		                                    data2:0];
		if (ev != nil) {
			[NSApp postEvent:ev atStart:YES];
		}
	});
}

static char *byspaceTrayLocale(void) {
 @autoreleasepool {
  NSString *lang = [[NSLocale preferredLanguages] firstObject];
  return strdup(lang ? [lang UTF8String] : "");
 }
}

static void byspaceTrayRun(const void *iconBytes, int iconLen, const char *versionLabel, const char *daemonLabel, const char *openLabel, const char *checkLabel, const char *restartLabel, const char *quitLabel) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];

		id delegate = createTrayDelegate();
		[NSApp setDelegate:delegate];

		NSStatusItem *item = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
		gStatusItem = item;

		if (iconBytes != NULL && iconLen > 0 && item.button != nil) {
			NSData *data = [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen];
			NSImage *img = [[NSImage alloc] initWithData:data];
			if (img != nil) {
				[img setSize:NSMakeSize(18, 18)];
				[img setTemplate:YES];
				item.button.image = img;
			}
			item.button.toolTip = @"BySpace";
		}

		NSMenu *menu = [[NSMenu alloc] initWithTitle:@"BySpace"];
		[menu setAutoenablesItems:NO];

		NSMenuItem *openItem = [[NSMenuItem alloc] initWithTitle:[NSString stringWithUTF8String:openLabel] action:@selector(onOpen:) keyEquivalent:@""];
		[openItem setTarget:delegate];
		[openItem setEnabled:YES];
		[menu addItem:openItem];

		[menu addItem:[NSMenuItem separatorItem]];

		NSString *vStr = versionLabel ? [NSString stringWithUTF8String:versionLabel] : @"Version dev";
		NSMenuItem *vItem = [[NSMenuItem alloc] initWithTitle:vStr action:nil keyEquivalent:@""];
		[vItem setEnabled:NO];
		[menu addItem:vItem];
		gVersionItem = vItem;

		NSString *dStr = daemonLabel ? [NSString stringWithUTF8String:daemonLabel] : @"Daemon: starting…";
		NSMenuItem *dItem = [[NSMenuItem alloc] initWithTitle:dStr action:nil keyEquivalent:@""];
		[dItem setEnabled:NO];
		[menu addItem:dItem];
		gDaemonItem = dItem;

		// The daemon's update state, rendered. It is never an action: the menu's actions all ask
		// the daemon.
		NSMenuItem *uItem = [[NSMenuItem alloc] initWithTitle:@"" action:nil keyEquivalent:@""];
		[uItem setEnabled:NO];
		[uItem setHidden:YES];
		[menu addItem:uItem];
		gUpdateItem = uItem;

		NSMenuItem *checkItem = [[NSMenuItem alloc] initWithTitle:[NSString stringWithUTF8String:checkLabel] action:@selector(onCheck:) keyEquivalent:@""];
		[checkItem setTarget:delegate];
		[checkItem setEnabled:YES];
		[menu addItem:checkItem];

		NSMenuItem *restartItem = [[NSMenuItem alloc] initWithTitle:[NSString stringWithUTF8String:restartLabel] action:@selector(onRestart:) keyEquivalent:@""];
		[restartItem setTarget:delegate];
		[restartItem setEnabled:YES];
		[menu addItem:restartItem];

		[menu addItem:[NSMenuItem separatorItem]];

		NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:[NSString stringWithUTF8String:quitLabel] action:@selector(onQuit:) keyEquivalent:@"q"];
		[quitItem setTarget:delegate];
		[quitItem setEnabled:YES];
		[menu addItem:quitItem];

		item.menu = menu;
		[NSApp run];
	}
}
*/
import "C"

import (
	"os"
	"runtime"
	"sync"
	"unsafe"
)

var (
	darwinTrayMu   sync.Mutex
	darwinTrayCB   trayCallbacks
	darwinStopChan chan struct{}
)

func init() {
	// Lock the main goroutine to the OS main thread (m0 / pthread_main_np() == 1)
	// during package initialization before runtime.main() unlocks it, as required
	// by AppKit/Cocoa for NSStatusBar and NSApplication.
	runtime.LockOSThread()
}

//export byspaceTrayAction
func byspaceTrayAction(action C.int) {
	darwinTrayMu.Lock()
	cb := darwinTrayCB
	darwinTrayMu.Unlock()

	switch int(action) {
	case 1:
		if cb.onOpen != nil {
			go cb.onOpen()
		}
	case 2:
		if cb.onRestart != nil {
			go cb.onRestart()
		}
	case 3:
		if cb.onCheck != nil {
			go cb.onCheck()
		}
	case 4:
		if cb.onQuit != nil {
			go cb.onQuit()
		}
	}
}

//export byspaceTrayOpenURL
func byspaceTrayOpenURL(cURL *C.char) {
	if cURL == nil {
		return
	}
	raw := C.GoString(cURL)
	darwinTrayMu.Lock()
	cb := darwinTrayCB
	darwinTrayMu.Unlock()
	if cb.onOpenURL != nil {
		go cb.onOpenURL(raw)
	}
}

func trayAvailable() bool {
	// BYSPACE_HEADLESS_TRAY is the switch for a machine that has a desktop and must not be given
	// an icon; BYSPACE_E2E is the suite's. AppKit itself refuses a process with no window server.
	return os.Getenv("BYSPACE_HEADLESS_TRAY") != "1" && os.Getenv("BYSPACE_E2E") != "1"
}

func platformTrayLocale() string {
	locale := C.byspaceTrayLocale()
	defer C.free(unsafe.Pointer(locale))
	return C.GoString(locale)
}

func runPlatformTray(initial trayViewState, cb trayCallbacks) error {
	darwinTrayMu.Lock()
	darwinTrayCB = cb
	darwinStopChan = make(chan struct{})
	stopCh := darwinStopChan
	darwinTrayMu.Unlock()

	if os.Getenv("BYSPACE_E2E") == "1" || os.Getenv("BYSPACE_HEADLESS_TRAY") == "1" {
		<-stopCh
		return nil
	}

	vStr := C.CString(initial.words.version + initial.version)
	defer C.free(unsafe.Pointer(vStr))
	dStr := C.CString(initial.daemonLabel)
	defer C.free(unsafe.Pointer(dStr))

	var iconPtr unsafe.Pointer
	var iconLen C.int
	if len(trayTemplatePNG) > 0 {
		iconPtr = unsafe.Pointer(&trayTemplatePNG[0])
		iconLen = C.int(len(trayTemplatePNG))
	}
	updatePlatformTray(initial)
	labels := [4]*C.char{}
	for i, label := range []string{initial.words.open, initial.words.check, initial.words.restart, initial.words.quit} {
		labels[i] = C.CString(label)
		defer C.free(unsafe.Pointer(labels[i]))
	}
	C.byspaceTrayRun(iconPtr, iconLen, vStr, dStr, labels[0], labels[1], labels[2], labels[3])
	return nil
}

func updatePlatformTray(st trayViewState) {
	if os.Getenv("BYSPACE_E2E") == "1" || os.Getenv("BYSPACE_HEADLESS_TRAY") == "1" {
		return
	}
	dStr := C.CString(st.daemonLabel)
	uStr := C.CString(st.updateLabel)
	C.byspaceTrayUpdate(dStr, uStr)
	C.free(unsafe.Pointer(dStr))
	C.free(unsafe.Pointer(uStr))
}

func stopPlatformTray() {
	// Taken out under the lock so two stops cannot both close it: Quit asks the daemon to stop and
	// stops the tray itself, and the daemon's answer arrives on the control goroutine.
	darwinTrayMu.Lock()
	ch := darwinStopChan
	darwinStopChan = nil
	darwinTrayMu.Unlock()
	if ch != nil {
		close(ch)
	}
	if os.Getenv("BYSPACE_E2E") == "1" || os.Getenv("BYSPACE_HEADLESS_TRAY") == "1" {
		return
	}
	C.byspaceTrayStop()
}
