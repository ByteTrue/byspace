package main_test

import (
	"bufio"
	"context"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRelayForeground(t *testing.T) {
	f := isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "relay", "--listen", "127.0.0.1:0")
	cmd.Env, cmd.Stderr = f.env, os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal("reading relay address:", err)
	}
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(strings.TrimSpace(line), "Ready on http://"))
	if err != nil || !addr.Addr().IsLoopback() {
		t.Fatalf("expected a loopback listener, got %q", line)
	}
	if got := f.request(addr.String(), "/health", 200); got != `{"status":"ok"}` {
		t.Fatalf("unexpected relay health: %s", got)
	}
	if runtime.GOOS == "windows" {
		// Windows does not support os.Process.Signal(os.Interrupt).
		return
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal("interrupted relay:", err)
	}
	listener, err := net.Listen("tcp", addr.String())
	if err != nil {
		t.Fatal("relay did not release its port:", err)
	}
	listener.Close()
}

func TestRelayHelp(t *testing.T) {
	f := isolated(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "byspace relay"},
		{[]string{"relay", "--help"}, "Usage of byspace relay:"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		cmd := exec.CommandContext(ctx, binary, tc.args...)
		cmd.Env = f.env
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil || !strings.Contains(string(out), tc.want) || !strings.Contains(string(out), "allow-origin") {
			t.Errorf("%v: %v\n%s", tc.args, err, out)
		}
	}
}

func TestRelayRejectsNonLoopback(t *testing.T) {
	f := isolated(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "relay", "--listen", "192.0.2.1:0")
	cmd.Env = f.env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(stdout) != 0 || !strings.Contains(stderr.String(), "loopback") {
		t.Fatalf("invalid relay listener: %v, stdout=%q stderr=%q", err, stdout, stderr.String())
	}
}
