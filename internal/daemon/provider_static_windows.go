package daemon

import (
	"errors"
	"os"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Directory junctions work without the file symlink privilege.
func linkProfileEntry(source, dest string, directory bool) error {
	if !directory {
		err := os.Symlink(source, dest)
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			return os.ErrPermission
		}
		return err
	}
	path, err := windows.UTF16PtrFromString(dest)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dest, 0700); err != nil {
		return err
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err == nil {
		data := winio.EncodeReparsePoint(&winio.ReparsePoint{Target: source, IsMountPoint: true})
		var n uint32
		err = windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &n, nil)
		windows.CloseHandle(handle)
	}
	if err != nil {
		_ = os.Remove(dest)
	}
	return err
}
