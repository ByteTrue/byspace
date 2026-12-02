//go:build windows

package proc

import (
	"errors"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
)

var openProcessForIdentity = windows.OpenProcess

func queryProcessIdentityPlatform(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	var lastErr error
	// An exiting process in Windows kernel teardown briefly returns ERROR_ACCESS_DENIED (from
	// STATUS_PROCESS_IS_TERMINATING) before disappearing from the process table.
	for attempt := 0; attempt < 8; attempt++ {
		h, err := openProcessForIdentity(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if err == nil {
			var created, exited, kernel, user windows.Filetime
			timesErr := windows.GetProcessTimes(h, &created, &exited, &kernel, &user)
			_ = windows.CloseHandle(h)
			if timesErr != nil {
				return "", true, timesErr
			}
			started := int64(created.HighDateTime)<<32 | int64(created.LowDateTime)
			return strconv.FormatInt(started, 10), true, nil
		}
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return "", false, nil
		}
		lastErr = err
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return "", true, err
		}
		if attempt < 7 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return "", true, lastErr
}
