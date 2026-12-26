//go:build windows

package proc

import "golang.org/x/sys/windows"

// ProcessAlive reports whether pid names a process that is still running.
//
// Windows has no signal 0. OpenProcess with SYNCHRONIZE gives a waitable handle; a process that
// has exited signals it regardless of its exit code. Reading GetExitCodeProcess and comparing to
// STILL_ACTIVE misreads a process that exited with code 259 as alive forever.
func ProcessAlive(pid int) bool {
	return processAliveWindows(pid, windows.OpenProcess, windows.WaitForSingleObject)
}

func processAliveWindows(pid int, open func(uint32, bool, uint32) (windows.Handle, error), wait func(windows.Handle, uint32) (uint32, error)) bool {
	if pid <= 0 {
		return false
	}
	handle, err := open(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// Like EPERM on Unix, a protected process may still be running.
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(handle)
	event, err := wait(handle, 0)
	return err != nil || event != windows.WAIT_OBJECT_0
}
