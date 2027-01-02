//go:build !windows

package daemon

import "os/exec"

func configureGitProcess(cmd *exec.Cmd) {}
