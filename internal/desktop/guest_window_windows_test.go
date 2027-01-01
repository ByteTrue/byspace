package desktop

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestWindowsGuestSurface(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// An invisible parent keeps this independent of the user's foreground window.
	const popup = 0x80000000
	parent, err := newStaticWindow(0, popup)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.destroy()
	child, err := createGuestWindow(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer child.destroy()
	other, err := createGuestWindow(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer other.destroy()
	if err := other.place(GuestAction{Right: 800, Bottom: 600}); err != nil {
		t.Fatal(err)
	}
	if err := child.place(GuestAction{Left: 35, Top: 75, Right: 535, Bottom: 475}); err != nil {
		t.Fatal(err)
	}
	first, _, _ := guestUser32.NewProc("GetWindow").Call(uintptr(parent), 5)
	var rect [4]int32
	ok, _, _ := guestUser32.NewProc("GetClientRect").Call(uintptr(child), uintptr(unsafe.Pointer(&rect)))
	if ok == 0 || rect != [4]int32{0, 0, 500, 400} || first != uintptr(child) {
		t.Fatal("guest behind another surface or incorrectly sized", first, child, rect)
	}
	child.hide()
	style, _, _ := guestUser32.NewProc("GetWindowLongW").Call(uintptr(child), ^uintptr(15))
	if style&0x10000000 != 0 {
		t.Fatal("background guest still visible")
	}
}
