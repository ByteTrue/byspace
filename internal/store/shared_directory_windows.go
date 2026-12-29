package store

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func directoryIdentity(path string, _ os.FileInfo) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &data); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x:%x:%x:%x", data.VolumeSerialNumber, data.FileIndexHigh, data.FileIndexLow, data.CreationTime.Nanoseconds()), nil
}
