//go:build windows

package daemonapi

import (
	"context"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
)

const ownerPipePrefix = `\\.\pipe\`

// NormalizeOwnerPipeEndpoint folds the standard prefix and pipe name to one spelling.
func NormalizeOwnerPipeEndpoint(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if len(trimmed) >= len(ownerPipePrefix) && strings.EqualFold(trimmed[:len(ownerPipePrefix)], ownerPipePrefix) {
		return ownerPipePrefix + strings.ToLower(trimmed[len(ownerPipePrefix):])
	}
	return trimmed
}

// DialOwnerEndpoint connects to the owner-only named pipe published by the daemon.
func DialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, NormalizeOwnerPipeEndpoint(endpoint))
}
