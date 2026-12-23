//go:build !windows

package server

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHostLinkSSHDialsWithUsernameAndPorts(t *testing.T) {
	binDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(binDir, "ssh-args.log")
	script := "#!/bin/sh\nexport BYSPACE_TEST_FAKE_SSH=1\nexec \"" + exe + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BYSPACE_TEST_FAKE_SSH_ARGS", argsFile)

	b, _, addrB := hostTestServer(t, t.TempDir())
	bPort := strings.TrimPrefix(addrB, "127.0.0.1:")
	setDaemonPassword(t, b, "ssh-password")
	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "ssh-owner")
	connection := "ssh://deploy@127.0.0.1:2222?daemonPort=" + bPort + "&password=ssh-password"
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "ssh_add",
		"input": map[string]any{"connection": connection},
	}, "hosts.add.response")
	online := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == b.ServerID()
	})
	if online["error"] != nil {
		t.Fatalf("ssh host = %+v", online)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("fake ssh args: %v", err)
	}
	args := string(raw)
	for _, want := range []string{"-p|2222", "-W|127.0.0.1:" + bPort, "deploy@127.0.0.1"} {
		if !strings.Contains(args, want) {
			t.Fatalf("ssh args %q missing %q", args, want)
		}
	}
}

func TestHostLinkSSHAuthenticationFailureUsesExplicitCode(t *testing.T) {
	binDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport BYSPACE_TEST_FAKE_SSH=1\nexec \"" + exe + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "ssh-auth-owner")
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "ssh_bad_add",
		"input": map[string]any{"connection": "ssh://deploy@bad-auth?daemonPort=1"},
	}, "hosts.add.response")
	offline := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "ssh_authentication_failed"
	})
	if offline["status"] != "offline" || offline["nextRetryAt"] == nil {
		t.Fatalf("ssh auth failure = %+v", offline)
	}
	errObj := offline["error"].(map[string]any)
	if !strings.Contains(errObj["message"].(string), "SSH authentication failed") {
		t.Fatalf("ssh auth error = %+v", errObj)
	}
}

func TestHostLinkPipeDialsUnixSocket(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "byspace.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	dest, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dest.Close() })
	httpServer := &http.Server{Handler: dest}
	go func() { _ = httpServer.Serve(listener) }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		_ = listener.Close()
	})

	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "pipe-owner")
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "pipe_add",
		"input": map[string]any{"connection": "pipe://" + socketPath},
	}, "hosts.add.response")
	online := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == dest.ServerID()
	})
	if online["targetDescription"] != "pipe://"+socketPath {
		t.Fatalf("pipe host = %+v", online)
	}
}

func TestHostLinkWindowsPipeOnUnixReportsUnsupportedTransport(t *testing.T) {
	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "pipe-unsupported-owner")
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "pipe_unsupported_add",
		"input": map[string]any{"connection": `pipe://\\.\pipe\byspace-test`},
	}, "hosts.add.response")
	failed := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return host["status"] == "error" && errObj != nil && errObj["code"] == "unsupported_transport"
	})
	if failed["nextRetryAt"] != nil {
		t.Fatalf("unsupported transport must be terminal: %+v", failed)
	}
}
