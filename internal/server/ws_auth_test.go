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

type helloRejectedWire struct {
	Type    string   `json:"type"`
	Reason  string   `json:"reason"`
	Accepts []string `json:"accepts"`
	Message string   `json:"message"`
}

func directHelloGate(t *testing.T, srv *Server) (context.Context, string) {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	return ctx, "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func writeHelloAndRead(t *testing.T, ctx context.Context, wsURL string, hello map[string]any) (string, *websocket.Conn, error) {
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
	return string(data), ws, nil
}

func TestDirectHelloStructuredRefusals(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "hunter2")
	ctx, wsURL := directHelloGate(t, srv)

	raw, ws, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-no-password", "clientType": "browser", "protocolVersion": 1,
	})
	var missing helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &missing); err != nil {
		t.Fatalf("refusal was not JSON: %s", raw)
	}
	if missing.Type != "hello.rejected" || missing.Reason != "password_required" ||
		len(missing.Accepts) != 1 || missing.Accepts[0] != "password" {
		t.Fatalf("missing password refusal = %+v", missing)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("missing password close status = %v, want 4401", websocket.CloseStatus(err))
	}

	raw, ws, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-wrong", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "wrong"},
	})
	var wrong helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &wrong); err != nil {
		t.Fatalf("wrong password refusal was not JSON: %s", raw)
	}
	if wrong.Type != "hello.rejected" || wrong.Reason != "incorrect_password" {
		t.Fatalf("wrong password refusal = %+v", wrong)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("wrong password close status = %v, want 4401", websocket.CloseStatus(err))
	}

	raw, ws, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-unsupported", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "invite", "token": "nope"},
	})
	var unsupported helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &unsupported); err != nil {
		t.Fatalf("unsupported credential refusal was not JSON: %s", raw)
	}
	if unsupported.Type != "hello.rejected" || unsupported.Reason != "invalid_credential" {
		t.Fatalf("unsupported credential refusal = %+v", unsupported)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 4401 {
		t.Fatalf("unsupported credential close status = %v, want 4401", websocket.CloseStatus(err))
	}

	raw, ws, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-bad-proto", "clientType": "browser", "protocolVersion": 99,
	})
	var incompatible helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &incompatible); err != nil {
		t.Fatalf("incompatible protocol refusal was not JSON: %s", raw)
	}
	if incompatible.Type != "hello.rejected" || incompatible.Reason != "incompatible_protocol" {
		t.Fatalf("incompatible protocol refusal = %+v", incompatible)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != 4003 {
		t.Fatalf("incompatible protocol close status = %v, want 4003", websocket.CloseStatus(err))
	}

	raw, _, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-ok", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "hunter2"},
	})
	var admitted struct {
		Type    string `json:"type"`
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Status   string `json:"status"`
				ServerID string `json:"serverId"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(raw), &admitted); err != nil {
		t.Fatalf("admission was not JSON: %s", raw)
	}
	if admitted.Message.Type != "status" || admitted.Message.Payload.Status != "server_info" ||
		admitted.Message.Payload.ServerID != srv.ServerID() {
		t.Fatalf("correct password did not admit the socket: %s", raw)
	}
}

func TestDirectHelloWithoutConfiguredPasswordAdmitsOwner(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)
	raw, _, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "direct-open", "clientType": "browser", "protocolVersion": 1,
	})
	var admitted struct {
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Status string `json:"status"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(raw), &admitted); err != nil ||
		admitted.Message.Type != "status" || admitted.Message.Payload.Status != "server_info" {
		t.Fatalf("passwordless direct hello was refused: %s", raw)
	}
}
