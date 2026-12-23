//go:build windows

package server

import "os"

func terminateProcess(p *os.Process) {
	if p != nil {
		_ = p.Kill()
	}
}
