//go:build windows

package proc

import "golang.org/x/sys/windows"

// ProcessAlive reports whether pid names a process that is still running.
//
// Windows has no signal 0. OpenProcess with SYNCHRONIZE gives a waitable handle; a process that
// has exited signals it regardless of its exit code. Reading GetExitCodeProcess and comparing to
// STILL_ACTIVE misreads a process that exited with code 259 as alive forever.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	event, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && event == uint32(windows.WAIT_TIMEOUT)
}
