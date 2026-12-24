//go:build windows

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func resolveOwnerEndpoint(homeDir string) (ownerEndpointSpec, error) {
	canonical, err := canonicalOwnerHome(homeDir)
	if err != nil {
		return ownerEndpointSpec{}, err
	}
	sum := sha256.Sum256([]byte(canonical))
	return ownerEndpointSpec{
		endpoint: `\\.\pipe\byspace-owner-` + hex.EncodeToString(sum[:16]),
	}, nil
}

// canonicalOwnerHome maps every spelling of one home directory to a single key.
// Windows paths are case-insensitive and may reach the same directory through a junction,
// short name or dot segments; hashing the raw spelling split one home across several pipes.
func canonicalOwnerHome(homeDir string) (string, error) {
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return "", err
	}
	if final, ok := finalOwnerHomePath(absHome); ok {
		absHome = final
	}
	return strings.ToLower(filepath.Clean(absHome)), nil
}

// finalOwnerHomePath asks Windows for the path behind junctions, directory symlinks, short
// names and alternate casing. A path that does not exist yet keeps its lexical absolute form.
func finalOwnerHomePath(path string) (string, bool) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	handle, err := windows.CreateFile(
		name,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", false
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	buf := make([]uint16, 260)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", false
		}
		if int(n) < len(buf) {
			final := windows.UTF16ToString(buf[:n])
			if strings.HasPrefix(final, `\\?\UNC\`) {
				final = `\\` + final[len(`\\?\UNC\`):]
			} else if strings.HasPrefix(final, `\\?\`) {
				final = final[len(`\\?\`):]
			}
			if final == "" {
				return "", false
			}
			return final, true
		}
		buf = make([]uint16, n+1)
	}
}

const ownerPipePrefix = `\\.\pipe\`

// normalizeOwnerPipeEndpoint folds the case of a named pipe path and its standard prefix.
// Windows pipe names are case-insensitive; publishing and dialing use one spelling.
func normalizeOwnerPipeEndpoint(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if len(trimmed) >= len(ownerPipePrefix) && strings.EqualFold(trimmed[:len(ownerPipePrefix)], ownerPipePrefix) {
		return ownerPipePrefix + strings.ToLower(trimmed[len(ownerPipePrefix):])
	}
	return trimmed
}

// listenOwnerEndpoint creates a named pipe whose security descriptor is protected and grants
// only the current user read and write access. No other user, group or built-in account has an
// ACE on the pipe.
func listenOwnerEndpoint(endpoint string) (net.Listener, error) {
	descriptor, err := ownerPipeSecurityDescriptor()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(normalizeOwnerPipeEndpoint(endpoint), &winio.PipeConfig{
		SecurityDescriptor: descriptor,
		InputBufferSize:    64 * 1024,
		OutputBufferSize:   64 * 1024,
	})
}

func dialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, normalizeOwnerPipeEndpoint(endpoint))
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
