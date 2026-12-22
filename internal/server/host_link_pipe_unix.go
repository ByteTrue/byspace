//go:build !windows

package server

import (
	"context"
	"errors"
	"net"
	"strings"
)

var errHostPipeUnsupported = errors.New("named pipes are only available on Windows")

func dialHostPipeConnection(ctx context.Context, socketPath string) (net.Conn, error) {
	if strings.HasPrefix(strings.ToLower(socketPath), `\\.\pipe\`) {
		return nil, errHostPipeUnsupported
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", socketPath)
}
