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
	"path/filepath"
	"strings"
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
