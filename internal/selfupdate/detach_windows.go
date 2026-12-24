//go:build windows

package selfupdate

import (
	"os/exec"
	"syscall"
)

const (
	winDetachedProc = 0x00000008
	winNewProcGroup = 0x00000200
)

func detachProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= winDetachedProc | winNewProcGroup
}
