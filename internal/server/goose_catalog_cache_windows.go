package server

import (
	"os"
	"syscall"
)

func gooseFileChangeIdentity(info os.FileInfo) any {
	return info.Sys().(*syscall.Win32FileAttributeData).CreationTime
}
