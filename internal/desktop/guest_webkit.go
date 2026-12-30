//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

/*
#cgo linux pkg-config: gtk4 webkitgtk-6.0 xscrnsaver x11
#cgo darwin LDFLAGS: -framework AppKit -framework WebKit -framework CoreGraphics
#include "guest_webkit.h"
*/
import "C"

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/cgo"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed guest.js
var guestScript string

var unavailable = errors.New("Visible test page unavailable")

type webkitBrowser struct {
	win  *application.WebviewWindow
	tabs map[int]*webkitTab
}

type webkitTab struct {
	*webkitBrowser
	id         int
	handle     cgo.Handle
	page       unsafe.Pointer
	visible    bool
	origin     string
	generation uint64
}

func newBrowser(win *application.WebviewWindow) BrowserSurface {
	return &webkitBrowser{win: win, tabs: map[int]*webkitTab{}}
}

func systemIdle() (uint32, error) {
	ms := C.bs_idle()
	if ms < 0 {
		return 0, errors.New("System idle time unavailable")
	}
	return uint32(ms), nil
}

func (b *webkitBrowser) Open(ctx context.Context, dir string, id int) error {
	if b.win == nil {
		return unavailable
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return application.InvokeSyncWithError(func() error {
		if b.win.NativeWindow() == nil || ctx.Err() != nil || b.tabs[id] != nil {
			return unavailable
		}
		if runtime.GOOS == "darwin" {
			id, err := webKitStoreID(dir)
			if err != nil {
				return err
			}
			dir = id
		}
		path := C.CString(dir)
		defer C.free(unsafe.Pointer(path))
		t := &webkitTab{webkitBrowser: b, id: id}
		t.handle = cgo.NewHandle(t)
		t.page = C.bs_open(b.win.NativeWindow(), path, C.uintptr_t(t.handle))
		if t.page == nil {
			t.handle.Delete()
			return unavailable
		}
		b.tabs[id] = t
		return nil
	})
}

//export bsAllowed
func bsAllowed(handle C.uintptr_t, url *C.char) C.int {
	t := cgo.Handle(handle).Value().(*webkitTab)
	if t.visible && t.origin != "" && testOrigin(C.GoString(url)) == t.origin {
		return 1
	}
	return 0
}

//export bsEvent
func bsEvent(handle C.uintptr_t, name, detail *C.char, back, forward C.int) {
	t := cgo.Handle(handle).Value().(*webkitTab)
	event, value := C.GoString(name), C.GoString(detail)
	data := fields{"event": event, "webContentsId": t.id}
	channel := "guest"
	switch event {
	case "did-start-loading":
		t.generation++
	case "did-navigate", "did-stop-loading":
		if testOrigin(value) != t.origin {
			return
		}
		data["url"], data["back"], data["forward"] = value, back != 0, forward != 0
	case "page-title-updated":
		data["title"] = value
	case "did-fail-load":
		t.generation++
		data["errorCode"], data["errorDescription"] = -2, "Page failed to load"
	case "guest-shortcut":
		channel = event
		data["action"] = value
	}
	post(t.win, fields{"event": channel, "value": data})
}

func (t *webkitTab) target() string {
	if !t.visible || t.page == nil || t.origin == "" || !t.win.IsFocused() {
		return ""
	}
	raw := C.GoString(C.bs_current(t.page))
	if testOrigin(raw) != t.origin {
		return ""
	}
	return fmt.Sprintf("%s\n%d", raw, t.generation)
}

type pageRequest struct {
	tab        *webkitTab
	target     string
	ctx        context.Context
	done       chan string
	screenshot bool
}

//export bsResult
func bsResult(handle C.uintptr_t, result *C.char) {
	h := cgo.Handle(handle)
	r := h.Value().(*pageRequest)
	h.Delete()
	value := ""
	if result != nil && r.ctx.Err() == nil && r.target == r.tab.target() {
		value = C.GoString(result)
		if r.screenshot {
			if value == "capture" {
				r.screenshot = false
				C.bs_capture(r.tab.page, C.uintptr_t(cgo.NewHandle(r)))
				return
			}
			value = ""
		}
	}
	r.done <- value
}

func (b *webkitBrowser) Do(ctx context.Context, id int, cmd string, a GuestAction) (string, error) {
	var done chan string
	value, err := application.InvokeSyncWithResultAndError(func() (string, error) {
		t := b.tabs[id]
		if t == nil || ctx.Err() != nil {
			return "", unavailable
		}
		if cmd == "close" {
			delete(b.tabs, id)
			t.visible = false
			C.bs_close(t.page)
			t.page = nil
			t.handle.Delete()
			return "", nil
		}
		if cmd == "bounds" {
			t.visible = a.Right > a.Left && a.Bottom > a.Top
			if !t.visible {
				t.generation++
			}
			C.bs_bounds(t.page, C.int(a.Left), C.int(a.Top), C.int(a.Right-a.Left), C.int(a.Bottom-a.Top))
			return "", nil
		}
		if !t.visible {
			return "", unavailable
		}
		switch cmd {
		case "navigate":
			if testOrigin(a.URL) == "" {
				return "", unavailable
			}
			t.origin = testOrigin(a.URL)
			t.generation++
			url := C.CString(a.URL)
			defer C.free(unsafe.Pointer(url))
			C.bs_navigate(t.page, url)
		case "focus", "back", "forward", "stop", "reload", "devtools":
			action := C.CString(cmd)
			defer C.free(unsafe.Pointer(action))
			if C.bs_action(t.page, action) == 0 {
				return "", unavailable
			}
		case "inspect", "browser_snapshot", "browser_fill", "browser_upload", "browser_screenshot", "capture":
			target := t.target()
			if target == "" {
				return "", unavailable
			}
			if cmd == "inspect" {
				return target, nil
			}
			if cmd != "capture" && target != a.URL {
				return "", unavailable
			}
			done = make(chan string, 1)
			req := &pageRequest{tab: t, target: target, ctx: ctx, done: done, screenshot: cmd == "browser_screenshot"}
			h := C.uintptr_t(cgo.NewHandle(req))
			if cmd == "capture" {
				C.bs_capture(t.page, h)
				break
			}
			raw, _, _ := strings.Cut(target, "\n")
			params, _ := json.Marshal([]string{cmd, raw, a.Ref, a.Value})
			script := C.CString("(" + strings.TrimSuffix(strings.TrimSpace(guestScript), ";") + ")(..." + string(params) + ")")
			defer C.free(unsafe.Pointer(script))
			C.bs_evaluate(t.page, script, h)
		default:
			return "", unavailable
		}
		return "", nil
	})
	if err != nil || done == nil {
		return value, err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case value := <-done:
		if value == "" {
			return "", unavailable
		}
		return value, nil
	}
}
