package daemon

import (
	"bytes"
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iconUser            = windows.NewLazySystemDLL("user32.dll")
	iconGDI             = windows.NewLazySystemDLL("gdi32.dll")
	createResourceIcon  = iconUser.NewProc("CreateIconFromResourceEx")
	inspectResourceIcon = iconUser.NewProc("GetIconInfo")
	destroyResourceIcon = iconUser.NewProc("DestroyIcon")
	deleteIconBitmap    = iconGDI.NewProc("DeleteObject")
	createIconDC        = iconGDI.NewProc("CreateCompatibleDC")
	deleteIconDC        = iconGDI.NewProc("DeleteDC")
	readIconPixels      = iconGDI.NewProc("GetDIBits")
)

// Only pass a single, fully contained 32-bit BI_RGB icon with a complete
// DWORD-aligned AND mask to Windows. The resource height counts both planes.
func bitmapIconPixels(b []byte) []byte {
	if len(b) < 62 || len(b) > maxProjectIconBytes || !bytes.Equal(b[:6], []byte{0, 0, 1, 0, 1, 0}) || b[6] != b[7] ||
		!bytes.Equal(b[8:14], []byte{0, 0, 1, 0, 32, 0}) {
		return nil
	}
	n := int(b[6])
	if n == 0 {
		n = 256
	}
	size := 4 * n * n
	total := size + 4*((n+31)/32)*n
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i:]) }
	if n > maxProjectIconSide || len(b) != 62+total || u(14) != uint32(40+total) || u(18) != 22 ||
		u(22) != 40 || u(26) != uint32(n) || u(30) != uint32(n*2) || u(34) != 1|32<<16 ||
		u(38) != 0 || (u(42) != 0 && u(42) != uint32(size) && u(42) != uint32(total)) || u(54) != 0 || u(58) != 0 {
		return nil
	}

	// Decode in memory at native size. No file, screen or window is involved.
	h, _, _ := createResourceIcon.Call(uintptr(unsafe.Pointer(&b[22])), uintptr(len(b)-22), 1, 0x30000, 0, 0, 0)
	if h == 0 {
		return nil
	}
	defer destroyResourceIcon.Call(h)
	var info struct {
		Icon, X, Y  uint32
		Mask, Color uintptr
	}
	ok, _, _ := inspectResourceIcon.Call(h, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return nil
	}
	if info.Mask != 0 {
		defer deleteIconBitmap.Call(info.Mask)
	}
	if info.Color == 0 {
		return nil
	}
	defer deleteIconBitmap.Call(info.Color)
	if info.Icon == 0 || info.Mask == 0 {
		return nil
	}
	dc, _, _ := createIconDC.Call(0)
	if dc == 0 {
		return nil
	}
	defer deleteIconDC.Call(dc)
	// Request top-down BGRA scanlines, independent of the source orientation.
	header := [11]int32{40, int32(n), -int32(n), 1 | 32<<16}
	pixels := make([]byte, size)
	lines, _, _ := readIconPixels.Call(dc, info.Color, 0, uintptr(n), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&header[0])), 0)
	if lines != uintptr(n) {
		return nil
	}
	return pixels
}
