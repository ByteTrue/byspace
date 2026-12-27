//go:build linux

package proc

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Linux records the process start in clock ticks since boot. Pair it with the
// boot ID because a daemon lock on disk can outlive the machine's current boot.
func queryProcessIdentityPlatform(pid int) (string, bool, error) {
	if pid <= 0 {
		return "", false, nil
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !ProcessAlive(pid) {
			return "", false, nil
		}
		return "", true, err
	}
	// comm (field 2) can itself contain whitespace and closing parentheses.
	record := string(stat)
	end := strings.LastIndexByte(record, ')')
	fields := strings.Fields(record[end+1:])
	const startTime = 22 - 3 // fields[0] is state (field 3).
	if end < 0 || len(fields) <= startTime {
		return "", true, fmt.Errorf("incomplete process stat for pid %d", pid)
	}
	if _, err := strconv.ParseUint(fields[startTime], 10, 64); err != nil {
		return "", true, err
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", true, err
	}
	return strings.TrimSpace(string(bootID)) + ":" + fields[startTime], true, nil
}
