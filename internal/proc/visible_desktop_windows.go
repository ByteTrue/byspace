//go:build windows

package proc

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// VisibleDesktop reports whether this process's window station shows a desktop. It is the question
// a headed affordance asks before it draws: a daemon in a service session or an SSH login has no
// desktop to show a tray or a dialog on, and it runs exactly the same without one.
func VisibleDesktop() bool {
	ws, _, _ := procGetWinStation.Call()
	if ws == 0 {
		return true
	}
	var flags struct{ inherit, reserved, flags uint32 }
	var n uint32
	const uoiFlags, wsfVisible = 1, 1
	ok, _, _ := procGetUserObjInfo.Call(ws, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return true
	}
	return flags.flags&wsfVisible != 0
}

var (
	procGetWinStation  = windows.NewLazySystemDLL("user32.dll").NewProc("GetProcessWindowStation")
	procGetUserObjInfo = windows.NewLazySystemDLL("user32.dll").NewProc("GetUserObjectInformationW")
)
