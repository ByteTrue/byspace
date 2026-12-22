//go:build windows

package server

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
)

// Named pipes are supported on Windows; the sentinel exists so the shared wire code can test
// for the Unix-only unsupported path without a nil error value.
var errHostPipeUnsupported = errors.New("named pipe transport is unavailable")

func dialHostPipeConnection(ctx context.Context, socketPath string) (net.Conn, error) {
	if !strings.HasPrefix(strings.ToLower(socketPath), `\\.\pipe\`) {
		socketPath = `\\.\pipe\` + strings.TrimPrefix(socketPath, `\`)
	}
	return winio.DialPipeContext(ctx, socketPath)
}
