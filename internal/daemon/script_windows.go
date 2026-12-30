package daemon

import (
	"os/exec"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func prepareCommand(cmd *exec.Cmd) {
	if dir, err := windows.GetSystemDirectory(); err == nil {
		cmd.Path = filepath.Join(dir, "cmd.exe")
		cmd.Err = nil
		cmd.SysProcAttr = &windows.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + cmd.Args[len(cmd.Args)-1] + `"`}
	}
}
