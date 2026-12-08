//go:build !windows

package chief

import (
	"errors"
	"os"
	"syscall"
)

// errDreamLockHeld reports that another holder has the lock.
var errDreamLockHeld = errors.New("the workspace memory lock is held")

// tryLockFile takes an exclusive lock on file without waiting and returns the release function.
func tryLockFile(file *os.File) (func() error, error) {
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errDreamLockHeld
		}
		return nil, err
	}
	return func() error { return syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }, nil
}
