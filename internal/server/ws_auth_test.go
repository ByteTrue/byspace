package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func dialDirectHelloGate(t *testing.T, srv *Server) (context.Context, string) {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx, "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func sendDirectHello(t *testing.T, ctx context.Context, wsURL string, hello map[string]any) (*websocket.Conn, string) {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	raw, _ := json.Marshal(hello)
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read hello response: %v", err)
	}
	return ws, string(data)
}

func TestDirectHelloStructuredRefusals(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "hunter2")
	ctx, wsURL := dialDirectHelloGate(t, srv)

	_, missing := sendDirectHello(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-no-password", "clientType": "browser", "protocolVersion": 1,
	})
	var missingFrame struct {
		Type    string   `json:"type"`
		Reason  string   `json:"reason"`
		Accepts []string `json:"accepts"`
	}
	if err := json.Unmarshal([]byte(missing), &missingFrame); err != nil {
		t.Fatalf("refusal was not JSON: %s", missing)
	}
	if missingFrame.Type != "hello.rejected" || missingFrame.Reason != "password_required" ||
		len(missingFrame.Accepts) != 1 || missingFrame.Accepts[0] != "password" {
		t.Fatalf("missing password refusal = %s", missing)
	}

	_, wrong := sendDirectHello(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-wrong", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "wrong"},
	})
	var wrongFrame struct {
		Type   string `json:"type"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(wrong), &wrongFrame); err != nil {
		t.Fatalf("wrong password refusal was not JSON: %s", wrong)
	}
	if wrongFrame.Type != "hello.rejected" || wrongFrame.Reason != "incorrect_password" {
		t.Fatalf("wrong password refusal = %s", wrong)
	}

	_, ok := sendDirectHello(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-ok", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "hunter2"},
	})
	if !strings.Contains(ok, `"status":"server_info"`) || !strings.Contains(ok, srv.ServerID()) {
		t.Fatalf("correct password did not admit the socket: %s", ok)
	}
}

func TestDirectHelloWithoutConfiguredPasswordAdmitsOwner(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	ctx, wsURL := dialDirectHelloGate(t, srv)
	_, reply := sendDirectHello(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-open", "clientType": "browser", "protocolVersion": 1,
	})
	if !strings.Contains(reply, `"status":"server_info"`) {
		t.Fatalf("passwordless direct hello was refused: %s", reply)
	}
}
