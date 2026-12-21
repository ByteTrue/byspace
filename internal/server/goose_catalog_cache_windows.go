package server

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func gooseFileChangeIdentity(path string, info os.FileInfo) any {
	creation := info.Sys().(*syscall.Win32FileAttributeData).CreationTime
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return creation
	}
	// FILE_READ_ATTRIBUTES grants metadata access only; credential bytes are never read.
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return creation
	}
	defer windows.CloseHandle(handle)
	var basic struct {
		CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
		FileAttributes                                          uint32
	}
	if windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))) != nil {
		return creation
	}
	return []int64{basic.CreationTime, basic.ChangeTime}
}
