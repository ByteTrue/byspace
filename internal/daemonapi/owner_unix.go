//go:build !windows

package daemonapi

import (
	"context"
	"net"
)

// DialOwnerEndpoint connects to the owner-only Unix socket published by the daemon.
func DialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", endpoint)
}
