//go:build windows

package server

import (
	"context"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
)

var errHostPipeUnsupported = nil

func dialHostPipeConnection(ctx context.Context, socketPath string) (net.Conn, error) {
	if !strings.HasPrefix(strings.ToLower(socketPath), `\\.\pipe\`) {
		socketPath = `\\.\pipe\` + strings.TrimPrefix(socketPath, `\`)
	}
	return winio.DialPipeContext(ctx, socketPath)
}
