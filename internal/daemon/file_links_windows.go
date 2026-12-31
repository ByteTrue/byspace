package daemon

import (
	"os"

	"golang.org/x/sys/windows"
)

func previewIdentity(f *os.File, _ os.FileInfo) (uint64, uint64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, 0, err
	}
	index := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	if index == 0 {
		return 0, 0, changedFile
	}
	return uint64(info.VolumeSerialNumber), index, nil
}

func singleFileLink(f *os.File, st os.FileInfo) bool {
	var info windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) == nil && info.NumberOfLinks == 1
}
