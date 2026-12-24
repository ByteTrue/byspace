//go:build windows

package server

// ignoreTunnelGracefulTermination is a no-op on Windows: taskkill without /F cannot close a
// console-only helper, so the graceful phase still expires before force termination.
func ignoreTunnelGracefulTermination() {}
