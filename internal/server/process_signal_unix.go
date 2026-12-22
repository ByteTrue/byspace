//go:build !windows

package server

import (
	"os"
	"syscall"
)

func terminateProcess(p *os.Process) {
	if p == nil {
		return
	}
	_ = p.Signal(syscall.SIGTERM)
}
