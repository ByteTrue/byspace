//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// terminalColumns asks `stty size` directly; only Unix platforms have stty.
func terminalColumns() int {
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	// `stty size` prints "<rows> <cols>".
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0
	}
	cols, err := strconv.Atoi(fields[1])
	if err != nil || cols <= 0 {
		return 0
	}
	return cols
}
