package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The settings toggle has to become a persisted `daemon.listen`, or it is only a stored boolean
// that the next start ignores. Before this, a home could say allowLanAccess:true while the daemon
// still bound 127.0.0.1 — the switch looked on and nothing was reachable.
func TestSetDaemonConfigTogglesLANThroughDaemonListen(t *testing.T) {
	t.Setenv("BYSPACE_LISTEN", "")
	homeDir := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "test", ListenAddr: "127.0.0.1:6777"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	setDaemonPassword(t, srv, "hunter2")
	owner := newOwnerTestServer(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _ := owner.dialAndReadHello(t, ctx, nil)

	patch := func(config map[string]any) map[string]any {
		t.Helper()
		frame, _ := json.Marshal(map[string]any{"type": "session", "message": map[string]any{
			"type":      "daemon.config.set.request",
			"requestId": "req_network",
			"config":    config,
		}})
		if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
		return readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	}
	setPassword := func(password any) map[string]any {
		t.Helper()
		requestID := "pw_" + time.Now().Format("150405.000000")
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type":      "daemon.auth.password.set.request",
			"requestId": requestID,
			"password":  password,
		})
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				Type    string `json:"type"`
				Message struct {
					Type    string         `json:"type"`
					Payload map[string]any `json:"payload"`
				} `json:"message"`
			}
			if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
				continue
			}
			if envelope.Message.Payload["requestId"] != requestID {
				continue
			}
			if envelope.Message.Type == "rpc_error" || envelope.Message.Type == "daemon.auth.password.set.response" {
				return envelope.Message.Payload
			}
		}
	}

	// 0. Clear the seeded password, then enabling LAN without one must be refused: every device on
	// the network could drive agents.
	cleared := setPassword(nil)
	if cleared["error"] != nil {
		t.Fatalf("clearing the password with LAN off failed: %v", cleared)
	}
	response := patch(map[string]any{"network": map[string]any{"allowLanAccess": true}})
	if response["error"] == nil {
		t.Fatal("enabling LAN without a password must be refused")
	}
	if got := srv.Store().PersistedListenAddr(); got != "" {
		t.Fatalf("the refused patch persisted daemon.listen = %q", got)
	}
	setResp := setPassword("hunter2-long")
	if setResp["error"] != nil || setResp["passwordConfigured"] != true {
		t.Fatalf("setting a password failed: %+v", setResp)
	}

	// 1. Enabling LAN writes the wildcard listen while keeping the bound port.
	response = patch(map[string]any{"network": map[string]any{"allowLanAccess": true}})
	if got := response["error"]; got != nil {
		t.Fatalf("enabling LAN failed: %v", got)
	}
	if got := srv.Store().PersistedListenAddr(); got != "0.0.0.0:6777" {
		t.Fatalf("daemon.listen = %q, want 0.0.0.0:6777", got)
	}
	network := response["config"].(map[string]any)["network"].(map[string]any)
	if network["allowLanAccess"] != true || network["tcpPort"] != float64(6777) {
		t.Fatalf("view = %v, want LAN on at port 6777", network)
	}

	// 2. Clearing the password while LAN is open would leave the daemon exposed. The password RPC
	// refuses it, and the old config-patch auth field cannot bypass the invariant.
	refusedClear := setPassword(nil)
	if refusedClear["error"] == nil {
		t.Fatal("clearing the password with LAN access on must be refused")
	}
	if srv.Store().DaemonPasswordHash() == "" {
		t.Fatal("the refused RPC cleared the password anyway")
	}
	response = patch(map[string]any{"auth": map[string]any{"password": nil}})
	if response["error"] != nil {
		t.Fatalf("old auth patch should be ignored, got %v", response["error"])
	}
	if srv.Store().DaemonPasswordHash() == "" {
		t.Fatal("the old config auth patch cleared the password")
	}

	// 3. Turning LAN off and clearing the password is allowed.
	response = patch(map[string]any{"network": map[string]any{"allowLanAccess": false}})
	if got := response["error"]; got != nil {
		t.Fatalf("closing LAN failed: %v", got)
	}
	if got := srv.Store().PersistedListenAddr(); got != "127.0.0.1:6777" {
		t.Fatalf("daemon.listen = %q, want 127.0.0.1:6777", got)
	}
	cleared = setPassword(nil)
	if cleared["error"] != nil || cleared["passwordConfigured"] != false {
		t.Fatalf("clearing the password after closing LAN failed: %+v", cleared)
	}
	if srv.Store().DaemonPasswordHash() != "" {
		t.Fatal("password was not cleared")
	}
}

func TestRawListenAndRelayConfigPatchesEnforcePasswordInvariant(t *testing.T) {
	t.Setenv("BYSPACE_LISTEN", "")
	srv := newIsolatedTestServer(t, t.TempDir())
	owner := newOwnerTestServer(t, srv)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _ := owner.dialAndReadHello(t, ctx, nil)

	patch := func(config map[string]any) map[string]any {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type":      "daemon.config.set.request",
			"requestId": "raw_invariant",
			"config":    config,
		})
		return readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	}
	if resp := patch(map[string]any{"listen": "0.0.0.0:6777"}); resp["error"] == nil {
		t.Fatal("raw listen patch opened LAN without a password")
	}
	// Relay admission is enforced in the encrypted hello, so relay endpoints can attach without a
	// daemon password for device credentials, invitations, and agent credentials.
	resp := patch(map[string]any{"relayEndpoints": []any{map[string]any{
		"id": "relay_a", "label": "A", "address": "127.0.0.1:1", "useTls": false, "enabled": true,
	}}})
	if resp["error"] != nil {
		t.Fatalf("raw relayEndpoints patch without a password rejected: %+v", resp["error"])
	}
	config, _ := resp["config"].(map[string]any)
	if endpoints, _ := config["relayEndpoints"].([]any); len(endpoints) != 1 {
		t.Fatalf("relayEndpoints patch was not persisted: %+v", config["relayEndpoints"])
	}
}
