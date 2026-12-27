//go:build !windows

package proc

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether pid names a process that still exists.
//
// Signal 0 performs the permission and existence check without delivering a signal. EPERM means
// the process exists but belongs to somebody else, which is still alive; only ESRCH is a dead pid.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
