//go:build perfbaseline

package server

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func perfOS(t *testing.T) (rss, handles, children int64) {
	pid := os.Getpid()
	out, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	perfCheck(t, err)
	kb, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	perfCheck(t, err)
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	perfCheck(t, err)
	for _, p := range procs {
		if int(p.Eproc.Ppid) == pid {
			children++
		}
	}
	fds, err := os.ReadDir("/dev/fd")
	perfCheck(t, err)
	return kb * 1024, int64(len(fds) - 1), children
}
