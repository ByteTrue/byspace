package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type ownerTestServer struct {
	server   *Server
	endpoint string
	httpSrv  *http.Server
	listener *OwnerListener
}

func newOwnerTestServer(t *testing.T, srv *Server) *ownerTestServer {
	t.Helper()
	ln, err := StartOwnerListener(srv.HomeDir())
	if err != nil {
		t.Fatalf("StartOwnerListener: %v", err)
	}
	httpSrv := &http.Server{Handler: srv, ConnContext: OwnerConnContext}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ln.Close()
	})
	return &ownerTestServer{server: srv, endpoint: ln.Endpoint(), httpSrv: httpSrv, listener: ln}
}

func (o *ownerTestServer) wsURL() string { return "ws://localhost/ws" }

func (o *ownerTestServer) httpClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", o.endpoint)
		},
	}}
}

func (o *ownerTestServer) dialWS(ctx context.Context) (*websocket.Conn, error) {
	ws, _, err := websocket.Dial(ctx, o.wsURL(), &websocket.DialOptions{
		HTTPClient: o.httpClient(),
	})
	return ws, err
}

func (o *ownerTestServer) dialAndReadHello(t *testing.T, ctx context.Context, hello map[string]any) (*websocket.Conn, map[string]any) {
	t.Helper()
	ws, err := o.dialWS(ctx)
	if err != nil {
		t.Fatalf("owner ws dial: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	if hello == nil {
		hello = map[string]any{
			"type": "hello", "clientId": "owner-test", "clientType": "cli", "protocolVersion": 1,
		}
	}
	raw, _ := json.Marshal(hello)
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	return ws, readUntilSessionType(t, ctx, ws, "status", "server_info")
}

func TestOwnerIPCListenerOwnershipAndPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket permission rules are verified on POSIX hosts")
	}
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

func TestOwnerIPCServesHTTPAndWSAsOwnerWithPasswordConfigured(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "owner-ipc-password")
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := owner.httpClient().Get("http://localhost/api/status")
	if err != nil {
		t.Fatalf("owner HTTP request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var statusPayload map[string]any
	_ = json.Unmarshal(body, &statusPayload)
	features, _ := statusPayload["features"].(map[string]any)
	if resp.StatusCode != http.StatusOK || statusPayload["passwordConfigured"] != true ||
		statusPayload["localCredentialAuth"] != true || features["connectedClients"] != true ||
		features["daemonPasswordManagement"] != true {
		t.Fatalf("owner /api/status = %d %s", resp.StatusCode, body)
	}

	// The same server still protects its normal TCP listener with the password.
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	normalResp, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = normalResp.Body.Close()
	if normalResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("normal TCP /api/status without password = %d, want 401", normalResp.StatusCode)
	}

	ws, info := owner.dialAndReadHello(t, ctx, nil)
	if info["localCredentialAuth"] != true || info["passwordConfigured"] != true {
		t.Fatalf("owner server_info = %+v", info)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "owner_clients",
	})
	list := readUntilSessionType(t, ctx, ws, "daemon.clients.list.response", "")
	sessions, _ := list["sessions"].([]any)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", list["sessions"])
	}
	entry := sessions[0].(map[string]any)
	if entry["authMethod"] != "local_credential" || entry["transport"] != "local_ipc" {
		t.Fatalf("owner session summary = %+v", entry)
	}
}

func TestServerDoesNotCreateCLICredentialAndRejectsLegacyHello(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	if _, err := os.Stat(filepath.Join(home, "cli-credential")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cli-credential file should not exist: %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	raw, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "legacy", "clientType": "cli", "protocolVersion": 1,
		"auth": map[string]any{"kind": "localCredential", "token": "legacy-token"},
	})
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, frame, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rejected helloRejectedWire
	if json.Unmarshal(frame, &rejected) != nil || rejected.Reason != "invalid_credential" {
		t.Fatalf("legacy localCredential hello = %s", frame)
	}
}

func TestOwnerIPCDoesNotGrantOwnerToAnotherUser(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("requires a non-root POSIX host")
	}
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
