//go:build darwin

package proc

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

// macOS exposes a process's start time in the kernel's kinfo_proc. Reading it through sysctl
// keeps identity checks native: spawning ps would depend on PATH and run an external process
// while the PID file lock is held.
func queryProcessIdentityPlatform(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		if !ProcessAlive(pid) {
			return "", false, nil
		}
		return "", true, err
	}
	if info == nil || int(info.Proc.P_pid) != pid {
		if !ProcessAlive(pid) {
			return "", false, nil
		}
		if info == nil {
			return "", true, errors.New("empty kinfo_proc for live pid")
		}
		return "", true, fmt.Errorf("kinfo_proc reported pid %d for pid %d", info.Proc.P_pid, pid)
	}
	started := info.Proc.P_starttime
	if started.Sec == 0 && started.Usec == 0 {
		return "", true, fmt.Errorf("empty start time for pid %d", pid)
	}
	return fmt.Sprintf("%d.%06d", started.Sec, started.Usec), true, nil
}
