//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

const addressInUse = syscall.EADDRINUSE

func prepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
