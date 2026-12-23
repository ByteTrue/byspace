package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func inviteRestrictedClient(t *testing.T, ctx context.Context, ownerWS *websocket.Conn, wsURL, clientID string, permissions []string) *websocket.Conn {
	t.Helper()
	requestID := "invite_" + clientID
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.invitation.create.request", "requestId": requestID,
		"targetKind": "new_account", "targetLabel": clientID,
		"targetPermissions": permissions,
		"expiresInMs":       600_000,
	})
	created := readUntilSessionType(t, ctx, ownerWS, "access.invitation.create.response", "")
	token, _ := created["token"].(string)
	if token == "" {
		t.Fatalf("invitation create response = %+v", created)
	}
	publicKey, privateKey := newTestDeviceKey(t)
	ws := dialInviteHello(t, ctx, wsURL, clientID+"-device", token, base64.StdEncoding.EncodeToString(publicKey), privateKey)
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

func readSessionResponseForTestRequest(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID string) (string, map[string]any) {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read response %s: %v", requestID, err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Type != "session" {
			continue
		}
		if envelope.Message.Payload["requestId"] != requestID {
			continue
		}
		return envelope.Message.Type, envelope.Message.Payload
	}
}

func TestRelayPermissionsFollowDaemonManageAndAccessManage(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	wsURL := directHelloGateURL(t, srv)
	ownerWS := dialOpenSession(t, ctx, wsURL, "owner-relay-perms")

	accessOnly := inviteRestrictedClient(t, ctx, ownerWS, wsURL, "access-only", []string{"access.manage"})
	sendSessionFrame(t, ctx, accessOnly, map[string]any{
		"type": "daemon.get_pairing_offer.request", "requestId": "offers_access",
	})
	responseType, payload := readSessionResponseForTestRequest(t, ctx, accessOnly, "offers_access")
	if responseType != "daemon.get_pairing_offer.response" {
		t.Fatalf("access.manage offers response = %s %+v", responseType, payload)
	}
	if _, ok := payload["offers"].([]any); !ok {
		t.Fatalf("offers payload = %+v, want offers array", payload)
	}

	before := srv.Store().LoadDaemonConfig()
	for _, patch := range []map[string]any{
		{"relayEndpoints": []any{map[string]any{"id": "relay_a", "label": "A", "address": "relay.example:443", "useTls": true, "enabled": false}}},
		{"app": map[string]any{"baseUrl": "https://web.example"}},
	} {
		sendSessionFrame(t, ctx, accessOnly, map[string]any{
			"type": "set_daemon_config_request", "requestId": "denied_patch", "config": patch,
		})
		responseType, payload = readSessionResponseForTestRequest(t, ctx, accessOnly, "denied_patch")
		if responseType != "status" || payload["status"] != "error" ||
			!strings.Contains(payload["error"].(string), "Permission denied") {
			t.Fatalf("access.manage-only patch %+v response = %s %+v", patch, responseType, payload)
		}
	}
	after := srv.Store().LoadDaemonConfig()
	if len(after["relayEndpoints"].([]any)) != len(before["relayEndpoints"].([]any)) {
		t.Fatalf("denied patch changed relayEndpoints: %+v", after["relayEndpoints"])
	}
	if after["app"] != nil {
		t.Fatalf("denied patch changed app: %+v", after["app"])
	}

	daemonOnly := inviteRestrictedClient(t, ctx, ownerWS, wsURL, "daemon-only", []string{"daemon.manage"})
	sendSessionFrame(t, ctx, daemonOnly, map[string]any{
		"type": "set_daemon_config_request", "requestId": "allowed_patch",
		"config": map[string]any{
			"relayEndpoints": []any{
				map[string]any{"id": "relay_a", "label": "A", "address": "relay.example:443", "useTls": true, "enabled": false},
			},
			"app": map[string]any{"baseUrl": "https://web.example/"},
		},
	})
	responseType, payload = readSessionResponseForTestRequest(t, ctx, daemonOnly, "allowed_patch")
	if responseType != "set_daemon_config_response" || payload["error"] != nil {
		t.Fatalf("daemon.manage patch response = %s %+v", responseType, payload)
	}
	config := srv.Store().LoadDaemonConfig()
	endpoints, err := store.RelayEndpointsFromConfig(config)
	if err != nil || len(endpoints) != 1 || endpoints[0].ID != "relay_a" {
		t.Fatalf("allowed relayEndpoints = %+v err=%v", endpoints, err)
	}
	app, _ := config["app"].(map[string]any)
	if app["baseUrl"] != "https://web.example" {
		t.Fatalf("allowed app.baseUrl = %#v", config["app"])
	}
}

func directHelloGateURL(t *testing.T, srv *Server) string {
	t.Helper()
	_, wsURL := directHelloGate(t, srv)
	return wsURL
}
