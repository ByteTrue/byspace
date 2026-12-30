package desktop

import (
	"errors"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/combridge"
	"golang.org/x/sys/windows"
)

// WebView2.idl. The high-level Chromium wrapper injects messaging scripts
// and owns a message loop. A guest must do neither. Keep ABI calls here,
// using the Wails loader and its reference-counted COM callbacks.
type webObject struct{ table *[76]uintptr }

//go:uintptrescapes
func (o *webObject) call(slot int, args ...uintptr) error {
	if o == nil {
		return errors.New("Browser is unavailable")
	}
	hr, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}
func (o *webObject) release() {
	if o != nil {
		o.call(2)
	}
}
func (o *webObject) query(guid string) (*webObject, error) {
	id, e := windows.GUIDFromString(guid)
	if e != nil {
		return nil, e
	}
	var v *webObject
	e = o.call(0, uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&v)))
	return v, e
}
func (o *webObject) object(slot int) (*webObject, error) {
	var v *webObject
	e := o.call(slot, uintptr(unsafe.Pointer(&v)))
	return v, e
}
func (o *webObject) number(slot int) int32 {
	var n int32
	if o.call(slot, uintptr(unsafe.Pointer(&n))) != nil {
		return -1
	}
	return n
}
func (o *webObject) text(slot int) string {
	var p *uint16
	if o.call(slot, uintptr(unsafe.Pointer(&p))) != nil || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

type controllerReady func(uintptr, unsafe.Pointer)
type navigationStart func(uintptr, unsafe.Pointer)
type navigationEnd func(uintptr, unsafe.Pointer)
type historyChanged func(uintptr, unsafe.Pointer)
type titleChanged func(uintptr, unsafe.Pointer)
type permissionRequested func(uintptr, unsafe.Pointer)
type popupRequested func(uintptr, unsafe.Pointer)
type resourceRequested func(uintptr, unsafe.Pointer)
type keyPressed func(uintptr, unsafe.Pointer)
type focusChanged func(uintptr, unsafe.Pointer)
type scriptResult func(uintptr, unsafe.Pointer)
type captureResult func(uintptr, unsafe.Pointer)
type downloadStarting func(uintptr, unsafe.Pointer)
type processFailed func(uintptr, unsafe.Pointer)

func register[T ~func(uintptr, unsafe.Pointer)](id string) {
	combridge.RegisterVTable[combridge.IUnknown, T]("{"+id+"}", func(this, sender uintptr, arg unsafe.Pointer) uintptr {
		combridge.Resolve[T](this)(sender, arg)
		return 0
	})
}
func init() {
	register[controllerReady]("6C4819F3-C9B7-4260-8127-C9F5BDE7F68C")
	register[navigationStart]("9ADBE429-F36D-432B-9DDC-F8881FBD76E3")
	register[navigationEnd]("D33A35BF-1C49-4F98-93AB-006E0533FE1C")
	register[historyChanged]("C79A420C-EFD9-4058-9295-3E8B4BCAB645")
	register[titleChanged]("F5F2B923-953E-4042-9F95-F3A118E1AFD4")
	register[permissionRequested]("15E1C6A3-C72A-4DF3-91D7-D097FBEC6BFD")
	register[popupRequested]("D4C185FE-C81C-4989-97AF-2D3FA7AB5651")
	register[resourceRequested]("AB00B74C-15F1-4646-80E8-E76341D25D71")
	register[keyPressed]("B29C7E28-FA79-41A8-8E44-65811C76DCB2")
	register[focusChanged]("05EA24BD-6452-4926-9014-4B82B498135D")
	register[scriptResult]("49511172-CC67-4BCA-9923-137112F4C4CC")
	register[captureResult]("5C4889F0-5EF6-4C5A-952C-D8F1B92D0574")
	register[downloadStarting]("EFEDC989-C396-41CA-83F7-07F845A55724")
	register[processFailed]("79E0AEA4-990B-42D9-AA1D-0FCC2E5BC7F1")
}
func observe[T ~func(uintptr, unsafe.Pointer)](obj *webObject, slot int, handle func(*webObject)) error {
	cb := combridge.New[T](func(_ uintptr, arg unsafe.Pointer) { handle((*webObject)(arg)) })
	defer cb.Close()
	var token int64
	return obj.call(slot, cb.Ref(), uintptr(unsafe.Pointer(&token)))
}
