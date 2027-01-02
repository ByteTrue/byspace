package daemon

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// Git's standard streams are pipes. A detached daemon must not create a
// console window for every background refresh.
func configureGitProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
