//go:build !windows

package server

import (
	"os/signal"
	"syscall"
)

// ignoreTunnelGracefulTermination makes the fake tunnel descendant ignore the graceful signal
// phase so shutdown timeout and force escalation are exercised for real.
func ignoreTunnelGracefulTermination() {
	signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
}
