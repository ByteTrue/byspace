package desktop

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Two WebView2 controllers with the same parent can leave the guest behind
// the full-window shell. Give it a clipping parent we can explicitly raise
// without moving focus. All calls stay on the Wails UI thread.
type guestHWND uintptr

var guestUser32 = windows.NewLazySystemDLL("user32.dll")
var (
	createGuest   = guestUser32.NewProc("CreateWindowExW")
	positionGuest = guestUser32.NewProc("SetWindowPos")
	showGuest     = guestUser32.NewProc("ShowWindow")
	destroyGuest  = guestUser32.NewProc("DestroyWindow")
)

func createGuestWindow(parent guestHWND) (guestHWND, error) {
	const (
		child        = 0x40000000
		clipChildren = 0x02000000
		clipSiblings = 0x04000000
	)
	if parent == 0 {
		return 0, unavailable
	}
	return newStaticWindow(parent, child|clipChildren|clipSiblings)
}
func newStaticWindow(parent guestHWND, style uintptr) (guestHWND, error) {
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, err := createGuest.Call(0, uintptr(unsafe.Pointer(class)), 0, style, 0, 0, 0, 0, uintptr(parent), 0, 0, 0)
	if hwnd == 0 {
		return 0, err
	}
	return guestHWND(hwnd), nil
}
func (w guestHWND) place(a GuestAction) error {
	const (
		top        = 0
		noActivate = 0x10
		show       = 0x40
	)
	ok, _, err := positionGuest.Call(uintptr(w), top, uintptr(a.Left), uintptr(a.Top), uintptr(a.Right-a.Left), uintptr(a.Bottom-a.Top), noActivate|show)
	if ok == 0 {
		return err
	}
	return nil
}
func (w guestHWND) hide() { showGuest.Call(uintptr(w), 0) }
func (w guestHWND) destroy() {
	if w != 0 {
		destroyGuest.Call(uintptr(w))
	}
}
