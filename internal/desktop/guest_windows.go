package desktop

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/combridge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

// All WebView2 state, including callbacks, lives on the Wails STA.
type windowsBrowser struct {
	win  application.Window
	tabs map[int]*nativeGuest
}
type nativeGuest struct {
	*windowsBrowser
	surface                        guestHWND
	id                             int
	env, controller, page, blocked *webObject
	ready                          chan error
	origin                         string
	visible, closed                bool
	generation, navigationID       uint64
}

var unavailable = errors.New("Visible test page unavailable")

func (b *windowsBrowser) Open(ctx context.Context, dir string, id int) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	g := &nativeGuest{windowsBrowser: b, id: id, ready: make(chan error, 1)}
	err := application.InvokeSyncWithError(func() error {
		if b.win.NativeWindow() == nil {
			return unavailable
		}
		b.tabs[id] = g
		return webviewloader.CreateCoreWebView2EnvironmentWithOptions(g, webviewloader.WithUserDataFolder(dir), webviewloader.WithExclusiveUserDataFolderAccess(true), webviewloader.WithAdditionalBrowserArguments("--disable-background-networking --disable-sync --no-proxy-server --disable-features=msEdgeShoppingAssistant"))
	})
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.ready:
		return err
	}
}

func (g *nativeGuest) EnvironmentCompleted(hr webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	hwnd := g.win.NativeWindow()
	if hr < 0 || env == nil || hwnd == nil || g.closed {
		g.ready <- unavailable
		return 0
	}
	surface, err := createGuestWindow(guestHWND(uintptr(hwnd)))
	if err != nil {
		g.ready <- err
		return 0
	}
	g.surface = surface
	env.AddRef()
	g.env = (*webObject)(unsafe.Pointer(env))
	cb := combridge.New[controllerReady](func(hr uintptr, arg unsafe.Pointer) {
		if int32(hr) < 0 || arg == nil || g.closed {
			g.ready <- unavailable
			return
		}
		g.controller = (*webObject)(arg)
		g.controller.call(1)
		g.ready <- g.configure()
	})
	defer cb.Close()
	if err := g.env.call(3, uintptr(g.surface), cb.Ref()); err != nil {
		g.ready <- err
	}
	return 0
}

func (g *nativeGuest) configure() error {
	c := g.controller
	if err := c.call(4, 0); err != nil {
		return err
	}
	p, err := c.object(25)
	if err != nil {
		return err
	}
	g.page = p
	settings, err := p.object(3)
	if err != nil {
		return err
	}
	defer settings.release()
	// No web messages, default dialogs, context menus, host objects,
	// password saving or autofill. Fail closed on older runtimes.
	for _, slot := range []int{6, 8, 14, 16} {
		if err = settings.call(slot, 0); err != nil {
			return err
		}
	}
	s4, err := settings.query("{CB56846C-4168-4D53-B04F-03B6D6796FF2}")
	if err != nil {
		return err
	}
	defer s4.release()
	if err = s4.call(26, 0); err != nil {
		return err
	}
	if err = s4.call(28, 0); err != nil {
		return err
	}
	p4, err := p.query("{20D02D59-6DF2-42DC-BD06-F98A694B1302}")
	if err != nil {
		return err
	}
	defer p4.release()
	reason, _ := windows.UTF16PtrFromString("Forbidden")
	headers, _ := windows.UTF16PtrFromString("Cache-Control: no-store")
	if err = g.env.call(4, 0, 403, uintptr(unsafe.Pointer(reason)), uintptr(unsafe.Pointer(headers)), uintptr(unsafe.Pointer(&g.blocked))); err != nil {
		return err
	}
	all, _ := windows.UTF16PtrFromString("*")
	return errors.Join(
		p.call(57, uintptr(unsafe.Pointer(all)), 0),
		observe[resourceRequested](p, 55, g.resource),
		observe[navigationStart](p, 7, g.start),
		observe[navigationStart](p, 17, func(a *webObject) { a.call(8, 1) }),
		observe[navigationEnd](p, 15, g.finish),
		observe[permissionRequested](p, 23, func(a *webObject) { a.call(7, 2) }),
		observe[popupRequested](p, 44, func(a *webObject) { a.call(6, 1) }),
		observe[downloadStarting](p4, 75, func(a *webObject) { a.call(5, 1) }),
		observe[historyChanged](p, 13, func(*webObject) { g.emit("did-navigate", nil) }),
		observe[titleChanged](p, 46, func(*webObject) { g.emit("page-title-updated", nil) }),
		observe[processFailed](p, 25, func(*webObject) { g.generation++; g.fail("Browser process stopped") }),
		observe[focusChanged](c, 15, func(*webObject) { g.emit("focus", nil) }),
		observe[keyPressed](c, 19, g.shortcut),
	)
}

func (g *nativeGuest) resource(a *webObject) {
	req, err := a.object(3)
	defer req.release()
	if err != nil || g.closed || g.origin == "" || testOrigin(req.text(3)) != g.origin {
		a.call(5, uintptr(unsafe.Pointer(g.blocked)))
	}
}
func (g *nativeGuest) start(a *webObject) {
	g.generation++
	if g.closed || !g.visible || g.origin == "" || testOrigin(a.text(3)) != g.origin {
		a.call(8, 1)
		g.fail("Navigation outside the approved test site blocked")
		return
	}
	// NavigationStarting and NavigationCompleted expose the same 64-bit ID.
	g.navigationID = 0
	a.call(9, uintptr(unsafe.Pointer(&g.navigationID)))
	g.emit("did-start-loading", nil)
}
func (g *nativeGuest) finish(a *webObject) {
	var id uint64
	if a.call(5, uintptr(unsafe.Pointer(&id))) == nil && g.navigationID != 0 && g.navigationID != id {
		return
	}
	if a.number(3) != 1 {
		const operationCanceled = 14 // COREWEBVIEW2_WEB_ERROR_STATUS_OPERATION_CANCELED
		if a.number(4) == operationCanceled {
			g.emit("load-cancelled", nil)
			return
		}
		g.fail("Page failed to load")
		return
	}
	g.emit("did-navigate", nil)
	g.emit("dom-ready", nil)
	g.emit("did-stop-loading", nil)
}
func (g *nativeGuest) fail(reason string) {
	g.emit("did-fail-load", fields{"errorDescription": reason, "errorCode": -2})
}
func (g *nativeGuest) emit(name string, data fields) {
	if g.closed {
		return
	}
	if data == nil {
		data = fields{}
	}
	data["event"], data["webContentsId"] = name, g.id
	if name == "did-navigate" || name == "did-stop-loading" {
		data["url"], data["back"], data["forward"] = g.page.text(4), g.page.number(38) == 1, g.page.number(39) == 1
	}
	if name == "page-title-updated" {
		data["title"] = g.page.text(48)
	}
	post(g.win, fields{"event": "guest", "value": data})
}

var getKeyState = windows.NewLazySystemDLL("user32.dll").NewProc("GetKeyState")

func (g *nativeGuest) shortcut(a *webObject) {
	ctrl, _, _ := getKeyState.Call(17)
	if ctrl&0x8000 == 0 || a.number(3) != 0 {
		return
	}
	switch a.number(4) {
	case 'L', 'T':
		a.call(8, 1)
		action := "focus-url"
		if a.number(4) == 'T' {
			action = "new-tab"
		}
		go func() {
			g.win.Focus()
			post(g.win, fields{"event": "guest-shortcut", "value": fields{"webContentsId": g.id, "action": action}})
		}()
	case 'R':
		a.call(8, 1)
		go application.InvokeSync(func() {
			if !g.closed && g.visible {
				g.page.call(31)
			}
		})
	}
}
func (g *nativeGuest) close() {
	g.closed = true
	delete(g.tabs, g.id)
	if g.controller != nil {
		g.controller.call(24)
	}
	g.page.release()
	g.controller.release()
	g.blocked.release()
	g.env.release()
	g.surface.destroy()
}

type nativeReply struct {
	value string
	err   error
}

func (b *windowsBrowser) Do(ctx context.Context, id int, cmd string, a GuestAction) (string, error) {
	done := make(chan nativeReply, 1)
	var target string
	err := application.InvokeSyncWithError(func() error {
		g := b.tabs[id]
		if g == nil {
			return unavailable
		}
		if cmd == "close" {
			g.close()
			return nil
		}
		if g.page == nil || !g.visible && cmd != "bounds" {
			return unavailable
		}
		switch cmd {
		case "bounds":
			g.visible = false
			if a.Right <= a.Left || a.Bottom <= a.Top {
				g.generation++
				g.surface.hide()
				return g.controller.call(4, 0)
			}
			rect := [4]int32{0, 0, int32(a.Right - a.Left), int32(a.Bottom - a.Top)}
			if err := g.controller.call(6, uintptr(unsafe.Pointer(&rect))); err != nil {
				g.surface.hide()
				return err
			}
			if err := g.controller.call(4, 1); err != nil {
				g.surface.hide()
				return err
			}
			if err := g.surface.place(a); err != nil {
				g.surface.hide()
				return err
			}
			g.visible = true
			return nil
		case "navigate":
			uri, err := windows.UTF16PtrFromString(a.URL)
			if err != nil {
				return err
			}
			g.origin = testOrigin(a.URL)
			return g.page.call(5, uintptr(unsafe.Pointer(uri)))
		case "focus":
			return g.controller.call(12, 0)
		case "back":
			return g.page.call(40)
		case "forward":
			return g.page.call(41)
		case "reload":
			return g.page.call(31)
		case "stop":
			return g.page.call(43)
		case "devtools":
			return g.page.call(51)
		case "inspect":
			target = g.target()
			if target == "" {
				return unavailable
			}
			return nil
		case "browser_snapshot", "browser_fill", "browser_upload", "browser_screenshot":
			if ctx.Err() != nil || a.URL == "" || a.URL != g.target() {
				return unavailable
			}
			return g.testAction(ctx, cmd, a, done)
		case "capture":
			return g.capture(done)
		}
		return unavailable
	})
	if err != nil || cmd != "capture" && !strings.HasPrefix(cmd, "browser_") {
		return target, err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case result := <-done:
		return result.value, result.err
	}
}

func (g *nativeGuest) capture(done chan nativeReply) error {
	generation := g.generation
	// Fixed command; no caller-provided methods, arguments or debugging port.
	method, _ := windows.UTF16PtrFromString("Page.captureScreenshot")
	opts, _ := windows.UTF16PtrFromString(`{"format":"png","captureBeyondViewport":false}`)
	cb := combridge.New[captureResult](func(hr uintptr, arg unsafe.Pointer) {
		var out struct{ Data string }
		if g.closed || !g.visible || generation != g.generation || int32(hr) < 0 || arg == nil || json.Unmarshal([]byte(windows.UTF16PtrToString((*uint16)(arg))), &out) != nil || out.Data == "" {
			done <- nativeReply{err: unavailable}
			return
		}
		done <- nativeReply{value: out.Data}
	})
	defer cb.Close()
	return g.page.call(36, uintptr(unsafe.Pointer(method)), uintptr(unsafe.Pointer(opts)), cb.Ref())
}

//go:embed guest.js
var guestScript string

var foregroundWindow = windows.NewLazySystemDLL("user32.dll").NewProc("GetForegroundWindow")

func (g *nativeGuest) target() string {
	hwnd, _, _ := foregroundWindow.Call()
	if g.closed || !g.visible || hwnd == 0 || hwnd != uintptr(g.win.NativeWindow()) {
		return ""
	}
	raw := g.page.text(4)
	if g.origin == "" || testOrigin(raw) != g.origin {
		return ""
	}
	return fmt.Sprintf("%s\n%d", raw, g.generation)
}

func (g *nativeGuest) testAction(ctx context.Context, cmd string, a GuestAction, done chan nativeReply) error {
	raw, _, _ := strings.Cut(a.URL, "\n")
	params, _ := json.Marshal([]string{cmd, raw, a.Ref, a.Value})
	script := "(" + strings.TrimSuffix(strings.TrimSpace(guestScript), ";") + ")(..." + string(params) + ")"
	source, err := windows.UTF16PtrFromString(script)
	if err != nil {
		return err
	}
	cb := combridge.New[scriptResult](func(hr uintptr, arg unsafe.Pointer) {
		var result string
		if ctx.Err() != nil || a.URL != g.target() || int32(hr) < 0 || arg == nil || json.Unmarshal([]byte(windows.UTF16PtrToString((*uint16)(arg))), &result) != nil || result == "" {
			done <- nativeReply{err: unavailable}
			return
		}
		if cmd == "browser_screenshot" {
			if result != "capture" || g.capture(done) != nil {
				done <- nativeReply{err: unavailable}
			}
			return
		}
		done <- nativeReply{value: result}
	})
	defer cb.Close()
	return g.page.call(29, uintptr(unsafe.Pointer(source)), cb.Ref())
}

func newBrowser(win application.Window) BrowserSurface {
	return &windowsBrowser{win: win, tabs: map[int]*nativeGuest{}}
}
