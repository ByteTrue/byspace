//go:build !windows

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const maxUnixSocketPathBytes = 103

func listenOwnerEndpoint(endpoint string) (net.Listener, error) {
	return net.Listen("unix", endpoint)
}

func dialOwnerEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", endpoint)
}

func resolveOwnerEndpoint(homeDir string) (ownerEndpointSpec, error) {
	uid := os.Getuid()
	xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	preferredDirectory := filepath.Join(os.TempDir(), fmt.Sprintf("byspace-%d", uid))
	if xdg != "" && filepath.IsAbs(xdg) {
		preferredDirectory = filepath.Join(xdg, "byspace")
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return ownerEndpointSpec{}, err
	}
	sum := sha256.Sum256([]byte(absHome))
	fileName := "owner-" + hex.EncodeToString(sum[:])[:16] + ".sock"
	directory := preferredDirectory
	endpoint := filepath.Join(directory, fileName)
	if len(endpoint) > maxUnixSocketPathBytes {
		directory = filepath.Join("/tmp", fmt.Sprintf("byspace-%d", uid))
		endpoint = filepath.Join(directory, fileName)
	}
	return ownerEndpointSpec{
		endpoint: endpoint,
		prepare: func() error {
			if err := ensurePrivateOwnerDirectory(directory, uid); err != nil {
				return err
			}
			return removeStaleOwnerSocket(endpoint)
		},
		secure: func() error {
			return enforceOwnerSocketMode(endpoint, uid)
		},
		cleanup: func() error {
			err := os.Remove(endpoint)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		},
	}, nil
}

func ensurePrivateOwnerDirectory(directory string, uid int) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create owner IPC directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("inspect owner IPC directory: %w", err)
	}
	if !info.IsDir() || !ownedBy(info, uid) {
		return errors.New("unsafe local IPC directory")
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(directory, 0o700); err != nil {
			return fmt.Errorf("secure owner IPC directory: %w", err)
		}
		info, err = os.Lstat(directory)
		if err != nil || !info.IsDir() || !ownedBy(info, uid) || info.Mode().Perm() != 0o700 {
			return errors.New("cannot secure local IPC directory")
		}
	}
	return nil
}

func ownedBy(info os.FileInfo, uid int) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == uid
}

func removeStaleOwnerSocket(socketPath string) error {
	existing, err := os.Lstat(socketPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect local IPC socket: %w", err)
	}
	if existing.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to replace non-socket endpoint: %s", socketPath)
	}
	probe, dialErr := net.DialTimeout("unix", socketPath, 250*time.Millisecond)
	if dialErr == nil {
		_ = probe.Close()
		return errors.New("local IPC socket is in use")
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, os.ErrNotExist) {
		return fmt.Errorf("probe local IPC socket: %w", dialErr)
	}
	current, err := os.Lstat(socketPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("re-inspect local IPC socket: %w", err)
	}
	if !os.SameFile(existing, current) {
		return errors.New("local IPC socket changed during startup")
	}
	if err := os.Remove(socketPath); err != nil {
		return fmt.Errorf("remove stale local IPC socket: %w", err)
	}
	return nil
}

func enforceOwnerSocketMode(socketPath string, uid int) error {
	if err := os.Chmod(socketPath, 0o600); err != nil {
		return fmt.Errorf("secure local IPC socket: %w", err)
	}
	info, err := os.Lstat(socketPath)
	if err != nil {
		return fmt.Errorf("inspect local IPC socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 || !ownedBy(info, uid) || info.Mode().Perm() != 0o600 {
		return errors.New("cannot secure local IPC socket")
	}
	return nil
}
