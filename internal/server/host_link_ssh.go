package server

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"

	"github.com/ByteTrue/byspace/internal/netguard"
)

const sshStderrLimit = 8192

type boundedSSHStderr struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (b *boundedSSHStderr) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, data...)
	if len(b.buf) > b.limit {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.limit:]...)
	}
	return len(data), nil
}

func (b *boundedSSHStderr) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

type hostSSHTunnel struct {
	listener net.Listener
	endpoint string
	target   *hostTarget

	mu      sync.Mutex
	conn    net.Conn
	cmd     *exec.Cmd
	stderr  *boundedSSHStderr
	failure string
	closed  bool

	done      chan struct{}
	doneOnce  sync.Once
	closeOnce sync.Once
}

func newHostSSHTunnel(_ context.Context, target *hostTarget) (*hostSSHTunnel, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tunnel := &hostSSHTunnel{
		listener: listener,
		endpoint: listener.Addr().String(),
		target:   target,
		stderr:   &boundedSSHStderr{limit: sshStderrLimit},
		done:     make(chan struct{}),
	}
	go tunnel.acceptLoop()
	return tunnel, nil
}

func buildSSHHostArgs(target *hostTarget) []string {
	args := []string{
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ClearAllForwardings=yes",
		"-o", "ExitOnForwardFailure=yes",
	}
	if target.sshPort != "" {
		args = append(args, "-p", target.sshPort)
	}
	args = append(args, "-W", "127.0.0.1:"+target.daemonPort, target.sshHost)
	return args
}

func (t *hostSSHTunnel) dial(ctx context.Context) (net.Conn, error) {
	var dialer net.Dialer
	return netguard.Wrap(dialer.DialContext)(ctx, "tcp", t.endpoint)
}

func (t *hostSSHTunnel) setFailure(message string) {
	t.mu.Lock()
	if t.failure == "" {
		t.failure = message
	}
	t.mu.Unlock()
}

func (t *hostSSHTunnel) finish() {
	t.doneOnce.Do(func() { close(t.done) })
}

func (t *hostSSHTunnel) acceptLoop() {
	conn, err := t.listener.Accept()
	if err != nil {
		t.finish()
		return
	}
	_ = t.listener.Close()
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = conn.Close()
		t.finish()
		return
	}
	t.conn = conn
	t.mu.Unlock()
	defer func() {
		_ = conn.Close()
		t.finish()
	}()

	cmd := proc.Command("ssh", buildSSHHostArgs(t.target)...)
	cmd.Env = os.Environ()
	cmd.Stderr = t.stderr
	stdin, stdinErr := cmd.StdinPipe()
	stdout, stdoutErr := cmd.StdoutPipe()
	if stdinErr != nil || stdoutErr != nil {
		t.setFailure("ssh failed to allocate pipes")
		return
	}
	if err := cmd.Start(); err != nil {
		t.setFailure(err.Error())
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return
	}
	t.cmd = cmd
	t.mu.Unlock()

	go func() {
		_, _ = io.Copy(stdin, conn)
		_ = stdin.Close()
	}()
	go func() {
		_, _ = io.Copy(conn, stdout)
		_ = conn.Close()
	}()

	waitErr := cmd.Wait()
	if waitErr != nil {
		t.mu.Lock()
		wasClosed := t.closed
		detail := strings.TrimSpace(t.stderr.String())
		t.mu.Unlock()
		if !wasClosed {
			if detail == "" {
				detail = waitErr.Error()
			}
			t.setFailure(detail)
		}
	}
}

func (t *hostSSHTunnel) waitFailure(timeout time.Duration) string {
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-t.done:
		case <-timer.C:
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failure != "" {
		return t.failure
	}
	return strings.TrimSpace(t.stderr.String())
}

func (t *hostSSHTunnel) close() {
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.closed = true
		conn := t.conn
		cmd := t.cmd
		t.mu.Unlock()
		_ = t.listener.Close()
		if conn != nil {
			_ = conn.Close()
		}
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
}

func sshFailureIsAuth(detail string) bool {
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "host key verification failed") ||
		strings.Contains(lower, "remote host identification has changed") ||
		strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "authentication failed")
}

func sshAuthenticationAttemptError(detail string) *hostLinkAttemptError {
	lower := strings.ToLower(detail)
	message := "SSH authentication failed. Check the SSH configuration on this daemon."
	if strings.Contains(lower, "host key verification failed") ||
		strings.Contains(lower, "remote host identification has changed") {
		message = "SSH host key verification failed. Check the SSH configuration on this daemon."
	}
	return &hostLinkAttemptError{
		code:    "ssh_authentication_failed",
		message: message,
	}
}
