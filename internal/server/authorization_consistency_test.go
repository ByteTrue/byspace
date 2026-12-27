package server

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func openAuthorizationTestServer(t *testing.T) (*Server, context.Context, string) {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	return srv, ctx, wsURL
}

func readSessionTypesUntilResponse(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType, requestID string) []string {
	t.Helper()
	var seen []string
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s %s: %v", wantType, requestID, err)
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
		seen = append(seen, envelope.Message.Type)
		if envelope.Message.Type == wantType && (requestID == "" || envelope.Message.Payload["requestId"] == requestID) {
			return seen
		}
	}
}

func TestSessionPermissionFiltersOutboundResponsesAndEvents(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "permission-owner")
	reader := dialSessionWithPermissions(t, ctx, wsURL, "permission-reader", []string{"workspace.read"})

	// An allowed read response still reaches the restricted session.
	sendSessionFrame(t, ctx, reader, map[string]any{"type": "project.list.request", "requestId": "reader_projects"})
	seen := readSessionTypesUntilResponse(t, ctx, reader, "project.list.response", "reader_projects")
	assertAbsentSessionTypes(t, seen, "providers_snapshot_update", "daemon_config_changed")

	// Denied requests still receive their own error outcome status without daemon.read.
	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "daemon.config.get.request", "requestId": "reader_config",
	})
	denied := readUntilSessionType(t, ctx, reader, "status", "error")
	if denied["requestId"] != "reader_config" || denied["error"] != "Permission denied for daemon.config.get.request" {
		t.Fatalf("restricted denied request = %+v", denied)
	}

	// Events and broadcast statuses requiring another permission are filtered out.
	srv.broadcastSessionMsg("providers_snapshot_update", map[string]any{
		"snapshotHash": "psh_permission_filter",
	})
	srv.broadcastSessionMsg("status", map[string]any{
		"status": "daemon_config_changed",
		"config": map[string]any{"providers": map[string]any{}},
	})
	// Workspace-readable events remain deliverable to the same session.
	srv.broadcastSessionMsg("workspace.label.update", map[string]any{
		"kind": "upsert", "generation": "g1", "seq": 1,
		"label": map[string]any{"name": "visible", "color": "sky"},
	})
	sendSessionFrame(t, ctx, reader, map[string]any{"type": "project.list.request", "requestId": "reader_barrier"})
	seen = readSessionTypesUntilResponse(t, ctx, reader, "project.list.response", "reader_barrier")
	assertAbsentSessionTypes(t, seen, "providers_snapshot_update", "status")
	if !containsSessionType(seen, "workspace.label.update") {
		t.Fatalf("workspace.read did not receive workspace label event: %v", seen)
	}

	// The owner retains full outbound delivery, including daemon-readable events.
	srv.broadcastSessionMsg("providers_snapshot_update", map[string]any{
		"snapshotHash": "psh_owner_seen",
	})
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "project.list.request", "requestId": "owner_barrier"})
	seen = readSessionTypesUntilResponse(t, ctx, owner, "project.list.response", "owner_barrier")
	if !containsSessionType(seen, "providers_snapshot_update") {
		t.Fatalf("owner did not receive providers snapshot event: %v", seen)
	}
}

func containsSessionType(seen []string, want string) bool {
	for _, messageType := range seen {
		if messageType == want {
			return true
		}
	}
	return false
}

func TestMultiSocketPermissionCeilingsStayIndependentAndIntersectSummary(t *testing.T) {
	_, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "multi-socket-owner")
	narrow := dialSessionWithPermissions(t, ctx, wsURL, "multi-socket", []string{"daemon.read", "workspace.read"})
	wide := dialSessionWithPermissions(t, ctx, wsURL, "multi-socket", []string{"daemon.read", "workspace.read", "workspace.write"})

	shared := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSessionByDeviceKey(sessions, "client:owner:multi-socket")
		return entry != nil && entry["socketCount"] == float64(2)
	})
	entry := findClientSessionByDeviceKey(shared, "client:owner:multi-socket")
	gotPermissions := sessionPermissionStrings(entry["permissions"])
	want := []string{"daemon.read", "workspace.read"}
	if len(gotPermissions) != len(want) || gotPermissions[0] != want[0] || gotPermissions[1] != want[1] {
		t.Fatalf("multi-socket session permissions = %v, want intersection %v", gotPermissions, want)
	}

	// Each physical socket keeps its own hello ceiling for authority checks.
	sendSessionFrame(t, ctx, narrow, map[string]any{
		"type": "agent.clear_attention.request", "requestId": "narrow_write", "agentId": "missing-agent",
	})
	narrowDenied := readUntilSessionType(t, ctx, narrow, "status", "error")
	if narrowDenied["requestId"] != "narrow_write" || !strings.Contains(narrowDenied["error"].(string), "Permission denied for agent.clear_attention.request") {
		t.Fatalf("narrow socket write = %+v, want permission denied", narrowDenied)
	}
	sendSessionFrame(t, ctx, wide, map[string]any{
		"type": "agent.clear_attention.request", "requestId": "wide_write", "agentId": "missing-agent",
	})
	wideResponse := readUntilSessionType(t, ctx, wide, "agent.clear_attention.response", "")
	if wideResponse["requestId"] != "wide_write" {
		t.Fatalf("wide socket write response = %+v", wideResponse)
	}

	// Losing the narrower socket restores the active session summary without changing the
	// remaining socket's authority.
	if err := narrow.Close(websocket.StatusNormalClosure, "narrow closed"); err != nil {
		t.Fatal(err)
	}
	remaining := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSessionByDeviceKey(sessions, "client:owner:multi-socket")
		return entry != nil && entry["socketCount"] == float64(1)
	})
	entry = findClientSessionByDeviceKey(remaining, "client:owner:multi-socket")
	gotPermissions = sessionPermissionStrings(entry["permissions"])
	want = []string{"daemon.read", "workspace.read", "workspace.write"}
	if len(gotPermissions) != len(want) || gotPermissions[0] != want[0] || gotPermissions[1] != want[1] || gotPermissions[2] != want[2] {
		t.Fatalf("session permissions after narrow socket closed = %v, want %v", gotPermissions, want)
	}
	sendSessionFrame(t, ctx, wide, map[string]any{
		"type": "agent.clear_attention.request", "requestId": "wide_after_close", "agentId": "missing-agent",
	})
	if response := readUntilSessionType(t, ctx, wide, "agent.clear_attention.response", ""); response["requestId"] != "wide_after_close" {
		t.Fatalf("wide socket after close = %+v", response)
	}
}

func TestMultiSocketAccountUpdateReappliesEachCeiling(t *testing.T) {
	_, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "multi-account-owner")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_multi_account",
		"targetKind": "new_account", "targetLabel": "Multi Account",
		"targetPermissions": []string{"daemon.read", "workspace.read", "workspace.write"},
		"expiresInMs":       600_000,
	})
	created := readUntilSessionType(t, ctx, owner, "access.invitation.create.response", "")
	inviteToken, _ := created["token"].(string)
	if inviteToken == "" {
		t.Fatalf("invitation create response = %+v", created)
	}
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	wide := dialInviteHello(t, ctx, wsURL, "multi-account", inviteToken, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, wide, "status", "server_info")
	sendSessionFrame(t, ctx, wide, map[string]any{"type": "access.status.get.request", "requestId": "multi_account_status"})
	status := readUntilSessionType(t, ctx, wide, "access.status.get.response", "")
	accountID, _ := status["currentAccount"].(map[string]any)["id"].(string)
	if accountID == "" {
		t.Fatalf("account status = %+v", status)
	}

	narrow := dialDeviceWithPermissions(t, ctx, wsURL, "multi-account", publicKeyB64, privateKey, []string{"daemon.read", "workspace.read"})
	eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSessionByDeviceKey(sessions, "client:"+accountID+":multi-account")
		return entry != nil && entry["socketCount"] == float64(2)
	})

	updateAccount := func(requestID string, permissions []string) {
		t.Helper()
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "access.account.update.request", "requestId": requestID,
			"accountId": accountID, "permissions": permissions,
		})
		response := readUntilSessionType(t, ctx, owner, "access.account.update.response", "")
		if response["requestId"] != requestID {
			t.Fatalf("account update %s = %+v", requestID, response)
		}
	}
	expectWrite := func(socket *websocket.Conn, requestID string, allowed bool) {
		t.Helper()
		sendSessionFrame(t, ctx, socket, map[string]any{
			"type": "agent.clear_attention.request", "requestId": requestID, "agentId": "missing-agent",
		})
		if allowed {
			response := readUntilSessionType(t, ctx, socket, "agent.clear_attention.response", "")
			if response["requestId"] != requestID {
				t.Fatalf("allowed write %s = %+v", requestID, response)
			}
			return
		}
		denied := readUntilSessionType(t, ctx, socket, "status", "error")
		if denied["requestId"] != requestID || !strings.Contains(denied["error"].(string), "Permission denied for agent.clear_attention.request") {
			t.Fatalf("denied write %s = %+v", requestID, denied)
		}
	}

	// Re-applying the same account permissions must not widen the narrow socket's hello ceiling.
	expectWrite(wide, "wide_before_update", true)
	expectWrite(narrow, "narrow_before_update", false)
	updateAccount("reapply_full", []string{"daemon.read", "workspace.read", "workspace.write"})
	expectWrite(wide, "wide_after_reapply", true)
	expectWrite(narrow, "narrow_after_reapply", false)

	// Dropping the account permission removes write authority from the wide socket; restoring it
	// widens the wide socket again while the narrow socket stays capped by its hello ceiling.
	updateAccount("drop_write", []string{"daemon.read", "workspace.read"})
	expectWrite(wide, "wide_after_drop", false)
	updateAccount("restore_full", []string{"daemon.read", "workspace.read", "workspace.write"})
	expectWrite(wide, "wide_after_restore", true)
	expectWrite(narrow, "narrow_after_restore", false)
}

func dialDeviceWithPermissions(t *testing.T, ctx context.Context, wsURL, clientID, publicKeyB64 string, privateKey ed25519.PrivateKey, permissions []string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": "Multi Account Device"},
		"capabilities": map[string]any{"deviceAuth": true},
	}
	if permissions != nil {
		hello["sessionPermissions"] = permissions
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read device challenge: %v", err)
	}
	challenge := decodeDeviceChallenge(t, string(data))
	sendDeviceProof(t, ctx, ws, challenge, privateKey)
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

func TestAgentCLIAndAgentMCPCapabilityTokensStaySeparate(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "agt_entry_separation", Provider: "mock", Cwd: t.TempDir()}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.setAgentMCPLaunching(rec.ID, true)
	cliToken, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	mcpToken, err := srv.issueAgentMCPToken(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	endpoint := ts.URL + agentMCPEndpointPath

	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, cliToken); status != http.StatusUnauthorized {
		t.Fatalf("Agent CLI credential reached Agent MCP endpoint: %d %s", status, body)
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, mcpToken); status != http.StatusOK {
		t.Fatalf("Agent MCP capability token failed at its own endpoint: %d %s", status, body)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	raw, _, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "mcp-token-on-ws", "clientType": "cli", "protocolVersion": WSProtocolVersion,
		"auth": map[string]any{"kind": "agentCredential", "token": mcpToken},
	})
	var refused helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &refused); err != nil || refused.Type != "hello.rejected" || refused.Reason != "invalid_credential" {
		t.Fatalf("Agent MCP token on WS agentCredential door = %s", raw)
	}
	raw, _, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "cli-token-on-ws", "clientType": "cli", "protocolVersion": WSProtocolVersion,
		"auth": map[string]any{"kind": "agentCredential", "token": cliToken},
	})
	if !strings.Contains(raw, `"status":"server_info"`) {
		t.Fatalf("Agent CLI credential rejected on WS agentCredential door: %s", raw)
	}
}

func TestRetiredPasswordSubmitMessageIsDeniedByAuthorization(t *testing.T) {
	_, ctx, wsURL := openAuthorizationTestServer(t)
	ws := dialOpenSession(t, ctx, wsURL, "retired-auth-message")
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "auth.password.submit.request", "requestId": "retired_auth", "password": "ignored",
	})
	readCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		_, data, err := ws.Read(readCtx)
		if err != nil {
			t.Fatalf("retired auth message received no authorization denial: %v", err)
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
		if envelope.Message.Type != "status" || envelope.Message.Payload["status"] != "error" ||
			envelope.Message.Payload["requestId"] != "retired_auth" ||
			envelope.Message.Payload["error"] != "Permission denied for auth.password.submit.request" {
			t.Fatalf("retired auth message response = %s", string(data))
		}
		return
	}
}

func findClientSessionByDeviceKey(sessions []map[string]any, deviceKey string) map[string]any {
	for _, session := range sessions {
		if session["deviceKey"] == deviceKey {
			return session
		}
	}
	return nil
}

func sessionPermissionStrings(raw any) []string {
	items, _ := raw.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if value, ok := item.(string); ok {
			out = append(out, value)
		}
	}
	return out
}
