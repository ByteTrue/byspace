package daemon

import (
	"golang.org/x/sys/windows"
	"os"
)

func singleFileLink(f *os.File, st os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1
}
