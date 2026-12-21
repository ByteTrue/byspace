//go:build windows

package opencodefixture

import (
	"golang.org/x/sys/windows"
	"os"
)

func hold(path string) func() {
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.CREATE_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		os.Exit(35)
	}
	writeFile(path + ".ready")
	return func() { _ = windows.CloseHandle(handle) }
}
