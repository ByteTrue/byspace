//go:build windows

package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openExternalUsageKey(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path = filepath.Clean(path)
	drive := filepath.VolumeName(path)
	if len(drive) != 2 || drive[1] != ':' {
		return nil, errUnsafeUsageKey
	}
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return nil, errUnsafeUsageKey
	}
	var mapping [32768]uint16
	if _, err := windows.QueryDosDevice(name, &mapping[0], uint32(len(mapping))); err != nil {
		return nil, err
	}
	target := windows.UTF16ToString(mapping[:])
	// Resolve only the local DOS drive mapping, never a filesystem reparse point.
	// Bind the native volume name itself, rather than checking a drive type and
	// reopening a drive letter whose mapping could change between those calls.
	if !localUsageVolume(target) {
		return nil, errUnsafeUsageKey
	}
	nativePath := target + strings.TrimPrefix(path, drive)
	metadata, err := openUsageKeyNT(ctx, nativePath, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE)
	if err != nil {
		return nil, err
	}
	defer metadata.Close()
	before, err := metadata.Stat()
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errUnsafeUsageKey
	}
	file, err := openUsageKeyNT(ctx, nativePath, windows.FILE_GENERIC_READ)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		file.Close()
		return nil, errUnsafeUsageKey
	}
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func localUsageVolume(target string) bool {
	target = strings.ToLower(target)
	for _, prefix := range []string{`\device\harddiskvolume`, `\device\cdrom`} {
		suffix, ok := strings.CutPrefix(target, prefix)
		if !ok || suffix == "" {
			continue
		}
		digits := true
		for _, char := range suffix {
			if char < '0' || char > '9' {
				digits = false
				break
			}
		}
		if digits {
			return true
		}
	}
	return false
}

func openUsageKeyNT(ctx context.Context, path string, access uint32) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := windows.NewNTUnicodeString(path)
	if err != nil {
		return nil, errUnsafeUsageKey
	}
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var handle windows.Handle
	var status windows.IO_STATUS_BLOCK
	// OBJ_DONT_REPARSE applies during the whole path walk, including ancestor
	// junctions. A check followed by an ordinary CreateFile would still race.
	err = windows.NtCreateFile(&handle, access, &attributes, &status, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		if err == windows.STATUS_REPARSE_POINT_ENCOUNTERED {
			return nil, errUnsafeUsageKey
		}
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
