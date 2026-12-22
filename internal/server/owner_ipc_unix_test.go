//go:build !windows

package server

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOwnerIPCListenerOwnershipAndPermissions(t *testing.T) {
	home := t.TempDir()
	spec, err := resolveOwnerEndpoint(home)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(spec.endpoint) {
		t.Fatalf("owner endpoint = %q, want an absolute path", spec.endpoint)
	}
	ln, err := StartOwnerListener(home)
	if err != nil {
		t.Fatalf("StartOwnerListener: %v", err)
	}
	defer func() { _ = ln.Close() }()
	if ln.Endpoint() != spec.endpoint {
		t.Fatalf("endpoint = %q, want %q", ln.Endpoint(), spec.endpoint)
	}
	dirInfo, err := os.Lstat(filepath.Dir(spec.endpoint))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("owner directory mode = %o, want 700", dirInfo.Mode().Perm())
	}
	if stat, ok := dirInfo.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Getuid() {
		t.Fatalf("owner directory owner = %v, want uid %d", dirInfo.Sys(), os.Getuid())
	}
	sockInfo, err := os.Lstat(spec.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if sockInfo.Mode()&os.ModeSocket == 0 || sockInfo.Mode().Perm() != 0o600 {
		t.Fatalf("owner socket mode = %v, want socket 0600", sockInfo.Mode())
	}
	if stat, ok := sockInfo.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Getuid() {
		t.Fatalf("owner socket uid = %v, want %d", sockInfo.Sys(), os.Getuid())
	}

	if err := ln.Close(); err != nil {
		t.Fatalf("close owner listener: %v", err)
	}
	if _, err := os.Lstat(spec.endpoint); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owner socket still exists after close: %v", err)
	}

	// A stale socket is reclaimed, while a non-socket path is refused instead of replaced.
	stale, err := net.Listen("unix", spec.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if unixLn, ok := stale.(*net.UnixListener); ok {
		unixLn.SetUnlinkOnClose(false)
	}
	_ = stale.Close()
	reclaimed, err := StartOwnerListener(home)
	if err != nil {
		t.Fatalf("stale socket was not reclaimed: %v", err)
	}
	_ = reclaimed.Close()

	if err := os.WriteFile(spec.endpoint, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := StartOwnerListener(home); err == nil {
		t.Fatal("non-socket file was replaced instead of refused")
	}
	if raw, err := os.ReadFile(spec.endpoint); err != nil || string(raw) != "not a socket" {
		t.Fatalf("non-socket file was modified: %q (%v)", raw, err)
	}
}

func TestOwnerIPCDoesNotGrantOwnerToAnotherUser(t *testing.T) {
	home := t.TempDir()
	spec, err := resolveOwnerEndpoint(home)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := StartOwnerListener(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	if _, err := exec.LookPath("sudo"); err != nil {
		// Without sudo, permission bits are the proof; verify the socket cannot be opened by group/other.
		info, err := os.Lstat(spec.endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("owner socket grants group/other access: %o", info.Mode().Perm())
		}
		return
	}
	cmd := exec.Command("sudo", "-n", "-u", "nobody", "test", "-r", spec.endpoint)
	if err := cmd.Run(); err == nil {
		t.Fatalf("another user can read the owner socket %s", spec.endpoint)
	}
}
