//go:build !windows

package server

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/ByteTrue/byspace/internal/proc"
)

// ignoreTunnelGracefulTermination makes the fake tunnel descendant ignore the graceful signal
// phase so shutdown timeout and force escalation are exercised for real.
func ignoreTunnelGracefulTermination() {
	signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
}

// startDetachedTunnelHolder starts a helper in its own session so it escapes the root tunnel
// CLI's process group while keeping the inherited output pipe open.
func startDetachedTunnelHolder(exe string) error {
	cmd := proc.Command(exe)
	cmd.Env = tunnelTestEnv("tunnel-holder")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
