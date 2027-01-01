package daemon

import (
	"bytes"
	"encoding/binary"
	"sort"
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

// Accept only complete, contiguous sets of square BI_RGB resources. Mixed
// icons fall through to the existing PNG extractor before any native decode.
func bitmapIconPixels(b []byte) []byte {
	if len(b) < 6 || len(b) > maxProjectIconBytes || !bytes.Equal(b[:4], []byte{0, 0, 1, 0}) {
		return nil
	}
	le := binary.LittleEndian
	count := int(le.Uint16(b[4:]))
	end := 6 + 16*count
	// Bound native resource creation independently of the byte limit.
	if count == 0 || count > 32 || end > len(b) {
		return nil
	}
	type frame struct{ offset, size, side int }
	frames := make([]frame, count)
	for i := range frames {
		e := b[6+16*i : 6+16*(i+1)]
		bits := int(le.Uint16(e[6:]))
		if e[0] != e[1] || e[2] != 0 || e[3] != 0 || le.Uint16(e[4:]) != 1 || (bits != 24 && bits != 32) {
			return nil
		}
		n := int(e[0])
		if n == 0 {
			n = 256
		}
		// The XOR color rows and AND mask rows are separately DWORD aligned.
		size := 4 * ((n*bits + 31) / 32) * n
		total := size + 4*((n+31)/32)*n
		offset := int(le.Uint32(e[12:]))
		if n > maxProjectIconSide || offset < end || 40+total > len(b)-offset || le.Uint32(e[8:]) != uint32(40+total) {
			return nil
		}
		dib := b[offset : offset+40]
		u := func(i int) uint32 { return le.Uint32(dib[i:]) }
		if u(0) != 40 || u(4) != uint32(n) || u(8) != uint32(2*n) || u(12) != 1|uint32(bits)<<16 ||
			u(16) != 0 || (u(20) != 0 && u(20) != uint32(size) && u(20) != uint32(total)) || u(32) != 0 || u(36) != 0 {
			return nil
		}
		frames[i] = frame{offset, 40 + total, n}
	}
	// Directory order need not match physical resource order.
	sort.Slice(frames, func(i, j int) bool { return frames[i].offset < frames[j].offset })
	for _, f := range frames {
		if f.offset != end {
			return nil
		}
		end += f.size
	}
	if end != len(b) {
		return nil
	}
	var largest []byte
	for _, f := range frames {
		pixels := decodeBitmapIconResource(b[f.offset:f.offset+f.size], f.side)
		if pixels == nil {
			return nil
		}
		if len(pixels) > len(largest) {
			largest = pixels
		}
	}
	return largest
}

func decodeBitmapIconResource(resource []byte, n int) []byte {
	// CreateIconFromResourceEx expects DWORD alignment. ICO offsets such as
	// 22 and 38 are unaligned, so give Windows a separate aligned allocation.
	resource = bytes.Clone(resource)
	h, _, _ := createResourceIcon.Call(uintptr(unsafe.Pointer(&resource[0])), uintptr(len(resource)), 1, 0x30000, 0, 0, 0)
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
	pixels := make([]byte, 4*n*n)
	lines, _, _ := readIconPixels.Call(dc, info.Color, 0, uintptr(n), uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&header[0])), 0)
	if lines != uintptr(n) {
		return nil
	}
	return pixels
}
