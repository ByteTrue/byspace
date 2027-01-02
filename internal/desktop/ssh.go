package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
	"github.com/gorilla/websocket"
)

var sshName = regexp.MustCompile(`^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_:][a-zA-Z0-9_:.-]*$`)

type sshErrors struct{ data []byte }

func (e *sshErrors) Write(p []byte) (int, error) {
	e.data = append(e.data, p[:min(len(p), 8192-len(e.data))]...)
	return len(p), nil
}

// A single SSH process carries one Daemon WebSocket over its stdio.
// No local network listener, general byte-stream API or remote command.
func (w *Window) dialSSH(ctx context.Context, t target) (*websocket.Conn, error) {
	if !sshName.MatchString(t.Host) || t.SSHPort != nil && *t.SSHPort == 0 || t.DaemonPort != nil && *t.DaemonPort == 0 {
		return nil, errors.New("Invalid SSH daemon target")
	}
	port := 6867
	if t.DaemonPort != nil {
		port = int(*t.DaemonPort)
	}
	addr := "127.0.0.1:" + strconv.Itoa(port)
	label := t.Host
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no", "-o", "ConnectTimeout=10", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no", "-o", "ForwardAgent=no"}
	if t.SSHPort != nil {
		p := strconv.Itoa(int(*t.SSHPort))
		label += ":" + p
		args = append(args, "-p", p)
	}
	if w.ConfirmSSH == nil || !w.ConfirmSSH(ctx, label+" → "+addr) {
		return nil, errors.New("SSH connection requires approval")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh", append(args, "-W", addr, t.Host)...)
	local.Detach(cmd)
	var detail sshErrors
	client, server := net.Pipe()
	cmd.Stderr = &detail
	cmd.Stdout = server
	// Both io.Copy loops must stop when either the process or the WebSocket
	// closes. Use explicit pipes so Wait cannot wait on its own stdin copier.
	input, err := cmd.StdinPipe()
	if err != nil {
		server.Close()
		client.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		server.Close()
		client.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() { io.Copy(input, server); input.Close(); cmd.Process.Kill() }()
	go func() { cmd.Wait(); server.Close(); close(done) }()
	d := websocket.Dialer{HandshakeTimeout: 12 * time.Second, NetDialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }}
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	c, resp, err := d.DialContext(ctx, "ws://"+addr+"/ws", nil)
	if err == nil {
		return c, nil
	}
	if resp != nil {
		resp.Body.Close()
	}
	client.Close()
	<-done
	if msg := strings.TrimSpace(string(detail.data)); msg != "" {
		return nil, fmt.Errorf("SSH: %s", msg)
	}
	return nil, fmt.Errorf("SSH daemon handshake: %w", err)
}
