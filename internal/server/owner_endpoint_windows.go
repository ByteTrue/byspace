//go:build windows

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func resolveOwnerEndpoint(homeDir string) (ownerEndpointSpec, error) {
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return ownerEndpointSpec{}, err
	}
	sum := sha256.Sum256([]byte(absHome))
	return ownerEndpointSpec{
		endpoint: "\\\\.\\pipe\\byspace-owner-" + hex.EncodeToString(sum[:16]),
	}, nil
}

// listenOwnerEndpoint creates a named pipe whose security descriptor is protected and grants
// only the current user read and write access. No other user, group or built-in account has an
// ACE on the pipe.
func listenOwnerEndpoint(endpoint string) (net.Listener, error) {
	descriptor, err := ownerPipeSecurityDescriptor()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: descriptor,
		InputBufferSize:    64 * 1024,
		OutputBufferSize:   64 * 1024,
	})
}

func dialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, endpoint)
}

func ownerPipeSecurityDescriptor() (string, error) {
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("resolve owner IPC user: %w", err)
	}
	if tokenUser.User.Sid == nil {
		return "", fmt.Errorf("resolve owner IPC user: missing user SID")
	}
	sid := tokenUser.User.Sid.String()
	if sid == "" {
		return "", fmt.Errorf("resolve owner IPC user: invalid user SID")
	}
	// Protected DACL (P) with one ACE granting the current user generic read/write (GRGW), and
	// the same user as the pipe owner. Setting the owner explicitly keeps the descriptor
	// self-contained; the owner is the daemon process user either way.
	return fmt.Sprintf("O:%sD:P(A;;GRGW;;;%s)", sid, sid), nil
}
