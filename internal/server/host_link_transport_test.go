package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
)

func runFakeSSHHelper() int {
	args := os.Args[1:]
	if argsFile := os.Getenv("BYSPACE_TEST_FAKE_SSH_ARGS"); argsFile != "" {
		file, err := os.OpenFile(argsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(file, strings.Join(args, "|"))
			_ = file.Close()
		}
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "ssh: no arguments")
		return 255
	}
	host := args[len(args)-1]
	if strings.Contains(host, "bad-auth") {
		fmt.Fprintln(os.Stderr, "Permission denied (publickey).")
		return 255
	}
	target := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-W" {
			target = args[i+1]
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "ssh: missing -W target")
		return 255
	}
	conn, err := net.Dial("tcp", target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ssh: "+err.Error())
		return 255
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		_ = conn.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(os.Stdout, conn)
	return 0
}

type testRelayWSAdapter struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (a *testRelayWSAdapter) SendText(text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageText, []byte(text))
}

func (a *testRelayWSAdapter) SendBinary(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageBinary, data)
}

func (a *testRelayWSAdapter) Close(code int, reason string) error {
	return a.ws.Close(websocket.StatusCode(code), reason)
}

func TestHostLinkRelayUsesPinnedE2EEAndV3RouteID(t *testing.T) {
	const routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
	keys, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gotServerID, gotRole, gotVersion string
	var gotHello map[string]any
	var relayErr string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotServerID = r.URL.Query().Get("serverId")
		gotRole = r.URL.Query().Get("role")
		gotVersion = r.URL.Query().Get("v")
		mu.Unlock()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		adapter := &testRelayWSAdapter{ws: ws}
		session := e2ee.NewDaemonSession(adapter, keys)
		for {
			mt, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			plain, err := session.Receive(e2ee.Frame{Data: raw, IsBinary: mt == websocket.MessageBinary})
			if err != nil {
				mu.Lock()
				relayErr = err.Error()
				mu.Unlock()
				return
			}
			if plain == nil || plain.IsBinary {
				continue
			}
			var envelope map[string]any
			if err := json.Unmarshal(plain.Data, &envelope); err != nil || envelope["type"] != "hello" {
				continue
			}
			mu.Lock()
			gotHello = envelope
			mu.Unlock()
			info, _ := json.Marshal(map[string]any{
				"type": "session",
				"message": map[string]any{
					"type": "status",
					"payload": map[string]any{
						"status": "server_info", "serverId": "srv_relay_fake", "hostname": "relay-fake",
						"version": "0.1.0",
						"features": map[string]any{
							"connectedHosts": true, "hostMultiplexing": true,
						},
					},
				},
			})
			if err := session.Send(e2ee.Frame{Data: info}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(relay.Close)

	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "relay-owner")
	connection := "relay://" + strings.TrimPrefix(relay.URL, "http://") + "/srv_relay_original?key=" +
		url.QueryEscape(e2ee.ExportKey(keys.PublicKey)) + "&route=" + routeID + "&ssl=false&security=protected"
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "relay_add",
		"input": map[string]any{"connection": connection},
	}, "hosts.add.response")
	online := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == "srv_relay_fake"
	})
	if online["error"] != nil {
		t.Fatalf("relay host = %+v", online)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotServerID != routeID || gotRole != "client" || gotVersion != "2" {
		t.Fatalf("relay query serverId=%q role=%q v=%q", gotServerID, gotRole, gotVersion)
	}
	if gotHello == nil || gotHello["hostLink"] != true {
		t.Fatalf("decrypted hello = %+v (relay err %q)", gotHello, relayErr)
	}
}

func TestHostLinkSSHDialsWithUsernameAndPorts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake ssh is unix-only")
	}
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
	if runtime.GOOS == "windows" {
		t.Skip("shell fake ssh is unix-only")
	}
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
	if runtime.GOOS == "windows" {
		t.Skip("unix socket pipe test")
	}
	socketPath := filepath.Join(t.TempDir(), "byspace.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	dest, err := New(Options{HomeDir: t.TempDir(), Version: "test"})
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
	if runtime.GOOS == "windows" {
		t.Skip("unix-only unsupported pipe case")
	}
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
