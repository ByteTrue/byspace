//go:build !windows

package terminal

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/aymanbagabas/go-pty"
)

func principal() (string, error) { return strconv.Itoa(os.Geteuid()), nil }
func workerPeer(c net.Conn, pid int, _ bool) bool {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return false
	}
	ok := false
	return raw.Control(func(fd uintptr) { ok = peerCredentials(int(fd), pid) }) == nil && ok
}

func socket(id identity) string { return filepath.Join("/tmp", "byspace-pty-"+id.Nonce, "control") }

type privateListener struct {
	net.Listener
	dir string
}

func (l privateListener) Close() error {
	err := l.Listener.Close()
	_ = os.Remove(l.dir)
	return err
}

func workerListen(id identity) (net.Listener, error) {
	path := socket(id)
	dir := filepath.Dir(path)
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	return privateListener{ln, dir}, nil
}

func workerDial(ctx context.Context, id identity) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", socket(id))
}

func detachWorker(cmd *exec.Cmd)                  { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func protect(data []byte, _ bool) ([]byte, error) { return data, nil }
func contain(*pty.Cmd) (func() error, error)      { return nil, nil }
