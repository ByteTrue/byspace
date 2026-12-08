//go:build windows

package chief

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// errDreamLockHeld reports that another holder has the lock.
var errDreamLockHeld = errors.New("the workspace memory lock is held")

// tryLockFile takes an exclusive lock on file without waiting and returns the release function.
func tryLockFile(file *os.File) (func() error, error) {
	overlapped := new(windows.Overlapped)
	handle := windows.Handle(file.Fd())
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(handle, flags, 0, 1, 0, overlapped); err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil, errDreamLockHeld
		}
		return nil, err
	}
	return func() error { return windows.UnlockFileEx(handle, 0, 1, 0, overlapped) }, nil
}
