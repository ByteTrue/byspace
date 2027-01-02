//go:build !windows

package local

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// MkdirPrivate creates one new directory, failing if the path already exists.
func MkdirPrivate(dir string) error { return os.Mkdir(dir, 0700) }

func checkPrivate(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("%s must be a private directory owned by this user (mode 0700)", dir)
	}
	return nil
}

func lock(f *os.File, wait bool) error {
	mode := syscall.LOCK_EX
	if !wait {
		mode |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), mode)
}

func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func socket(home string) string {
	name := filepath.Join(home, "owner.sock")
	if len(name) < 100 {
		return name
	}
	// Unix socket paths are limited to 104 bytes on Darwin. Keep the fallback
	// in a user-private directory, never directly in the shared temporary dir.
	return fmt.Sprintf("/tmp/byspace-%d/%x.sock", os.Geteuid(), sha256.Sum256([]byte(home)))
}

// Listen is called only while holding this home's supervisor lock.
func Listen(home string) (net.Listener, error) {
	return listen(socket(home))
}
func listen(name string) (net.Listener, error) {
	if err := Prepare(filepath.Dir(name)); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(name); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("occupied owner path %s", name)
		}
		if err := os.Remove(name); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", name)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(name, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func Dial(ctx context.Context, home string) (net.Conn, error) {
	return dial(ctx, socket(home))
}
func dial(ctx context.Context, name string) (net.Conn, error) {
	if err := checkPrivate(filepath.Dir(name)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, fmt.Errorf("untrusted local owner socket")
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", name)
}

func DesktopPath(home string) string                  { return socket(home) + ".ui" }
func ListenDesktop(home string) (net.Listener, error) { return listen(DesktopPath(home)) }
func DialDesktop(ctx context.Context, home string) (net.Conn, error) {
	return dial(ctx, DesktopPath(home))
}
