//go:build windows

package server

import (
	"os"

	"github.com/ByteTrue/byspace/internal/proc"
)

// ignoreTunnelGracefulTermination is a no-op on Windows: taskkill without /F cannot close a
// console-only helper, so the graceful phase still expires before force termination.
func ignoreTunnelGracefulTermination() {}

// startDetachedTunnelHolder starts an intermediate helper that spawns a holder with the output
// pipe inherited and exits. The holder is no longer linked to the root in the process snapshot
// tree, so root tree shutdown cannot reach it.
func startDetachedTunnelHolder(exe string) error {
	cmd := proc.Command(exe)
	cmd.Env = tunnelTestEnv("tunnel-holder-spawner")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
