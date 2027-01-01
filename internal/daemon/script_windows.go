package daemon

import (
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Winsock bind errors use a different code from Go's synthetic syscall.EADDRINUSE.
const addressInUse = windows.WSAEADDRINUSE

func prepareCommand(cmd *exec.Cmd) {
	if dir, err := windows.GetSystemDirectory(); err == nil {
		cmd.Path = filepath.Join(dir, "cmd.exe")
		cmd.Err = nil
		cmd.SysProcAttr = &windows.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + cmd.Args[len(cmd.Args)-1] + `"`}
	}
}
