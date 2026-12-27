package server

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/coder/websocket"
)

func dialInviteDeviceWithKey(
	t *testing.T,
	ctx context.Context,
	wsURL, clientID, token, publicKeyB64 string,
	privateKey ed25519.PrivateKey,
) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"invite":       token,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": "Test Device"},
		"capabilities": map[string]any{"deviceAuth": true},
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read invite challenge: %v", err)
	}
	challenge := decodeDeviceChallenge(t, string(data))
	sendDeviceProof(t, ctx, ws, challenge, privateKey)
	return ws
}

func readSessionPayloadForRequest(
	t *testing.T,
	ctx context.Context,
	ws *websocket.Conn,
	messageType, requestID string,
) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s %s: %v", messageType, requestID, err)
		}
		payload, ok := matchSessionFrame(data, messageType, "")
		if !ok {
			continue
		}
		if got, _ := payload["requestId"].(string); got != requestID {
			continue
		}
		return payload
	}
}

func readErrorPayloadForRequest(
	t *testing.T,
	ctx context.Context,
	ws *websocket.Conn,
	requestID string,
) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for error %s: %v", requestID, err)
		}
		payload, ok := matchSessionFrame(data, "status", "error")
		if !ok {
			continue
		}
		if got, _ := payload["requestId"].(string); got != requestID {
			continue
		}
		return payload
	}
}

func expectClearAttention(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID string, allowed bool) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.clear_attention.request", "requestId": requestID, "agentId": "missing-agent",
	})
	if allowed {
		response := readSessionPayloadForRequest(t, ctx, ws, "agent.clear_attention.response", requestID)
		if response["requestId"] != requestID {
			t.Fatalf("agent.clear_attention.request response = %+v", response)
		}
		return
	}
	denied := readErrorPayloadForRequest(t, ctx, ws, requestID)
	if denied["status"] != "error" || !strings.Contains(denied["error"].(string), "Permission denied for agent.clear_attention.request") {
		t.Fatalf("denied agent.clear_attention.request = %+v", denied)
	}
}

func TestAccessControlSerializesAccountUpdatesAndPreservesCeilings(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "access-order-owner")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_alice",
		"targetKind": "new_account", "targetLabel": "Alice",
		"targetPermissions": []string{"daemon.read", "workspace.read", "workspace.write"},
		"expiresInMs":       600_000,
	})
	created := readSessionPayloadForRequest(t, ctx, owner, "access.invitation.create.response", "invite_alice")
	token, _ := created["token"].(string)
	if token == "" {
		t.Fatalf("invitation response = %+v", created)
	}
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	wide := dialInviteDeviceWithKey(t, ctx, wsURL, "alice-device", token, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, wide, "status", "server_info")
	sendSessionFrame(t, ctx, wide, map[string]any{"type": "access.status.get.request", "requestId": "alice_status"})
	status := readSessionPayloadForRequest(t, ctx, wide, "access.status.get.response", "alice_status")
	aliceID, _ := status["currentAccount"].(map[string]any)["id"].(string)
	if aliceID == "" {
		t.Fatalf("alice status = %+v", status)
	}
	narrow := dialDeviceWithPermissions(
		t, ctx, wsURL, "alice-device", publicKeyB64, privateKey,
		[]string{"daemon.read", "workspace.read"},
	)

	expectClearAttention(t, ctx, wide, "wide_before_update", true)
	expectClearAttention(t, ctx, narrow, "narrow_before_update", false)

	oldEntered := make(chan struct{})
	releaseOld := make(chan struct{})
	var oldOnce sync.Once
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseOld) }) }
	t.Cleanup(release)
	srv.accessControl.beforeApply = func(change *accessChange) {
		effect, ok := change.effect.(accountUpdateEffect)
		if !ok || !effect.permissionsChanged {
			return
		}
		if accessContainsString(effect.permissions, "workspace.write") {
			return
		}
		oldOnce.Do(func() {
			close(oldEntered)
			<-releaseOld
		})
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "drop_write",
		"accountId": aliceID, "permissions": []string{"daemon.read", "workspace.read"},
	})
	awaitSignal(t, oldEntered, "older account update reaches the apply gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "restore_write",
		"accountId":   aliceID,
		"permissions": []string{"daemon.read", "workspace.read", "workspace.write"},
	})
	restored := readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "restore_write")
	if restored["requestId"] != "restore_write" {
		t.Fatalf("restore response = %+v", restored)
	}
	release()
	dropped := readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "drop_write")
	if dropped["requestId"] != "drop_write" {
		t.Fatalf("stale update response = %+v", dropped)
	}

	// The newer committed permissions win even though the older handler returned last.
	expectClearAttention(t, ctx, wide, "wide_after_updates", true)
	expectClearAttention(t, ctx, narrow, "narrow_after_updates", false)

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_after_updates",
	})
	clients := readSessionPayloadForRequest(t, ctx, owner, "daemon.clients.list.response", "clients_after_updates")
	var entry map[string]any
	for _, rawSession := range clients["sessions"].([]any) {
		candidate := rawSession.(map[string]any)
		if candidate["deviceKey"] == "client:"+aliceID+":alice-device" {
			entry = candidate
			break
		}
	}
	if entry == nil {
		t.Fatalf("alice session missing: %+v", clients)
	}
	summaryPermissions := sessionPermissionStrings(entry["permissions"])
	if len(summaryPermissions) != 2 ||
		summaryPermissions[0] != "daemon.read" || summaryPermissions[1] != "workspace.read" {
		t.Fatalf("session permissions = %v, want ceiling intersection daemon.read/workspace.read", summaryPermissions)
	}

	sendSessionFrame(t, ctx, wide, map[string]any{"type": "access.status.get.request", "requestId": "alice_status_after"})
	afterStatus := readSessionPayloadForRequest(t, ctx, wide, "access.status.get.response", "alice_status_after")
	wantCurrent := sessionPermissionStrings(afterStatus["currentAccount"].(map[string]any)["permissions"])
	if len(wantCurrent) != 3 ||
		wantCurrent[0] != "daemon.read" || wantCurrent[1] != "workspace.read" || wantCurrent[2] != "workspace.write" {
		t.Fatalf("persisted account permissions = %v, want latest restore_write", wantCurrent)
	}
}

func startDeviceProofHandshake(
	t *testing.T,
	ctx context.Context,
	wsURL, clientID, publicKeyB64 string,
	privateKey ed25519.PrivateKey,
	permissions []string,
) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": WSProtocolVersion,
		"device":       map[string]any{"alg": "ed25519", "publicKeyB64": publicKeyB64, "label": "Test Device"},
		"capabilities": map[string]any{"deviceAuth": true},
	}
	if permissions != nil {
		hello["sessionPermissions"] = permissions
	}
	raw, _ := json.Marshal(hello)
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read device challenge: %v", err)
	}
	challenge := decodeDeviceChallenge(t, string(data))
	sendDeviceProof(t, ctx, ws, challenge, privateKey)
	return ws
}

func createAccessTestAccountAndDevice(
	t *testing.T,
	ctx context.Context,
	owner *websocket.Conn,
	wsURL, clientID string,
	permissions []string,
) (string, string, ed25519.PrivateKey, *websocket.Conn) {
	t.Helper()
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.upsert_external.request", "requestId": "upsert_alice",
		"provider": "test", "subject": "alice", "label": "Alice", "permissions": permissions,
	})
	upsert := readSessionPayloadForRequest(t, ctx, owner, "access.account.upsert_external.response", "upsert_alice")
	accountID, _ := upsert["account"].(map[string]any)["id"].(string)
	if accountID == "" {
		t.Fatalf("upsert response = %+v", upsert)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_alice_existing",
		"targetKind": "existing_account", "targetAccountId": accountID,
		"expiresInMs": 600_000,
	})
	invite := readSessionPayloadForRequest(t, ctx, owner, "access.invitation.create.response", "invite_alice_existing")
	token, _ := invite["token"].(string)
	publicKey, privateKey := newTestDeviceKey(t)
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey)
	ws := dialInviteDeviceWithKey(t, ctx, wsURL, clientID, token, publicKeyB64, privateKey)
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return accountID, publicKeyB64, privateKey, ws
}

func TestAccessControlStaleAdmissionAfterRevocationIsRejected(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "revoke-admission-owner")
	accountID, publicKeyB64, privateKey, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-device",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-device")

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseAdmission := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseAdmission)
	srv.accessControl.beforeAdmission = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	pending := startDeviceProofHandshake(t, ctx, wsURL, "alice-pending", publicKeyB64, privateKey, nil)
	awaitSignal(t, entered, "device admission reaches the finalization gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.revoke.request", "requestId": "revoke_alice", "accountId": accountID,
	})
	revoked := readSessionPayloadForRequest(t, ctx, owner, "access.account.revoke.response", "revoke_alice")
	if revoked["revoked"] != true {
		t.Fatalf("revoke response = %+v", revoked)
	}
	releaseAdmission()

	_, raw, err := pending.Read(ctx)
	if err != nil {
		t.Fatalf("read rejection: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(raw, &refusal); err != nil {
		t.Fatalf("refusal frame = %s err=%v", raw, err)
	}
	if refusal.Reason != "account_revoked" {
		t.Fatalf("refusal = %+v, want account_revoked", refusal)
	}
	if status, _, err := pending.Read(ctx); websocket.CloseStatus(err) != wsCloseAuthFailed {
		t.Fatalf("rejected admission close = %d (err=%v), want %d, status=%d", websocket.CloseStatus(err), err, wsCloseAuthFailed, status)
	}
	srv.mu.Lock()
	for _, session := range srv.clientSessions {
		if session.AccountID == accountID {
			srv.mu.Unlock()
			t.Fatalf("revoked account still has session %+v", session)
		}
	}
	srv.mu.Unlock()
	if _, ok := srv.connectionRegistry.snapshot(aliceSink); ok {
		t.Fatal("revoked account sink still has a connection context")
	}
	if held := servedSinkResources(srv, aliceSink); len(held) != 0 {
		t.Fatalf("revoked account sink still holds resources: %v", held)
	}
	select {
	case <-ctx.Done():
		t.Fatal("alice session was not evicted")
	default:
	}
	_ = alice
}

func TestAccessControlStaleAdmissionRevalidatesUpdatedPermissions(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "permission-admission-owner")
	accountID, publicKeyB64, privateKey, wide := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-wide",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseAdmission := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseAdmission)
	srv.accessControl.beforeAdmission = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	pending := startDeviceProofHandshake(t, ctx, wsURL, "alice-second", publicKeyB64, privateKey, nil)
	awaitSignal(t, entered, "second device admission reaches the finalization gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "drop_write_during_admission",
		"accountId": accountID, "permissions": []string{"daemon.read", "workspace.read"},
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "drop_write_during_admission")
	releaseAdmission()
	readUntilSessionType(t, ctx, pending, "status", "server_info")

	expectClearAttention(t, ctx, pending, "pending_after_drop", false)
	expectClearAttention(t, ctx, wide, "wide_after_drop", false)

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "restore_write_during_admission",
		"accountId":   accountID,
		"permissions": []string{"daemon.read", "workspace.read", "workspace.write"},
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "restore_write_during_admission")
	expectClearAttention(t, ctx, pending, "pending_after_restore", true)
}

func TestAccessControlStaleUnprotectedAdmissionAfterPolicyProtectIsRejected(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "policy-admission-owner")

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseAdmission := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseAdmission)
	srv.accessControl.beforeAdmission = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	pending, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pending.CloseNow() })
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "policy-race-client", "clientType": "browser", "protocolVersion": 1,
	})
	if err := pending.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered, "unprotected admission reaches the finalization gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.policy.set.request", "requestId": "protect_during_admission", "mode": "protected",
	})
	protected := readSessionPayloadForRequest(t, ctx, owner, "access.policy.set.response", "protect_during_admission")
	if protected["policy"].(map[string]any)["mode"] != "protected" {
		t.Fatalf("protect response = %+v", protected)
	}
	releaseAdmission()

	_, raw, err := pending.Read(ctx)
	if err != nil {
		t.Fatalf("read policy refusal: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(raw, &refusal); err != nil {
		t.Fatalf("policy refusal frame = %s err=%v", raw, err)
	}
	if refusal.Reason != "auth_required" {
		t.Fatalf("policy refusal = %+v, want auth_required", refusal)
	}
}

func TestAccessControlFailureLeavesPermissionsAndAllowsRetry(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "failure-owner")
	accountID, _, _, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-failure",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)
	revisionBefore := srv.access.currentRevision()
	statePath := filepath.Join(srv.HomeDir(), "access.json")
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "failed_update",
		"accountId": accountID, "permissions": []string{"daemon.read", "workspace.read"},
	})
	failed := readSessionPayloadForRequest(t, ctx, owner, "rpc_error", "failed_update")
	if failed["code"] != "handler_error" {
		t.Fatalf("failed update error = %+v", failed)
	}
	if got := srv.access.currentRevision(); got != revisionBefore {
		t.Fatalf("revision after failed update = %d, want %d", got, revisionBefore)
	}
	expectClearAttention(t, ctx, alice, "alice_after_failed_update", true)
	sendSessionFrame(t, ctx, alice, map[string]any{"type": "access.status.get.request", "requestId": "status_after_failed_update"})
	status := readSessionPayloadForRequest(t, ctx, alice, "access.status.get.response", "status_after_failed_update")
	perms := sessionPermissionStrings(status["currentAccount"].(map[string]any)["permissions"])
	if len(perms) != 3 {
		t.Fatalf("permissions after failed update = %v, want original full permissions", perms)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "retry_update",
		"accountId": accountID, "permissions": []string{"daemon.read", "workspace.read"},
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "retry_update")
	expectClearAttention(t, ctx, alice, "alice_after_retry", false)

	// A failed revocation must not revoke the account or evict its live sessions.
	revisionBefore = srv.access.currentRevision()
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.revoke.request", "requestId": "failed_revoke", "accountId": accountID,
	})
	failedRevoke := readSessionPayloadForRequest(t, ctx, owner, "rpc_error", "failed_revoke")
	if failedRevoke["code"] != "handler_error" {
		t.Fatalf("failed revoke error = %+v", failedRevoke)
	}
	if got := srv.access.currentRevision(); got != revisionBefore {
		t.Fatalf("revision after failed revoke = %d, want %d", got, revisionBefore)
	}
	sendSessionFrame(t, ctx, alice, map[string]any{"type": "ping", "requestId": "alive_after_failed_revoke"})
	_ = readSessionPayloadForRequest(t, ctx, alice, "pong", "alive_after_failed_revoke")
	sendSessionFrame(t, ctx, alice, map[string]any{"type": "access.status.get.request", "requestId": "status_after_failed_revoke"})
	status = readSessionPayloadForRequest(t, ctx, alice, "access.status.get.response", "status_after_failed_revoke")
	if perms := sessionPermissionStrings(status["currentAccount"].(map[string]any)["permissions"]); len(perms) != 2 {
		t.Fatalf("permissions after failed revoke = %v, want prior update", perms)
	}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.revoke.request", "requestId": "retry_revoke", "accountId": accountID,
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.revoke.response", "retry_revoke")
	closed, _ := waitForWebSocketClose(ctx, alice)
	if closed != wsCloseAuthFailed {
		t.Fatalf("evicted alice close = %d, want %d", closed, wsCloseAuthFailed)
	}
}

func TestAccessControlReconnectGraceAndRevocationRecovery(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "reconnect-owner")
	accountID, publicKeyB64, privateKey, alice := createAccessTestAccountAndDevice(
		t, ctx, owner, wsURL, "alice-reconnect",
		[]string{"daemon.read", "workspace.read", "workspace.write"},
	)
	aliceSink := connectionSinkForClientID(t, srv, "alice-reconnect")
	sessionID := srv.clientSessionID(aliceSink)
	if sessionID == "" {
		t.Fatal("alice session has no id")
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "observe_clients", "observe": true,
	})
	observed := readSessionPayloadForRequest(t, ctx, owner, "daemon.clients.list.response", "observe_clients")
	if observed["subscriptionId"] == nil {
		t.Fatalf("clients observe response = %+v", observed)
	}
	if err := alice.Close(websocket.StatusNormalClosure, "sleep"); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := owner.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for reconnect-grace notification: %v", err)
		}
		payload, ok := matchSessionFrame(data, "daemon.clients.changed", "")
		if !ok {
			continue
		}
		graceful := false
		for _, raw := range payload["sessions"].([]any) {
			entry := raw.(map[string]any)
			if entry["sessionId"] == sessionID && entry["socketCount"] == float64(0) {
				graceful = true
			}
		}
		if graceful {
			break
		}
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "update_grace",
		"accountId": accountID, "label": "Alice Updated",
		"permissions": []string{"daemon.read", "workspace.read"},
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", "update_grace")

	reconnected := startDeviceProofHandshake(t, ctx, wsURL, "alice-reconnect", publicKeyB64, privateKey, nil)
	readUntilSessionType(t, ctx, reconnected, "status", "server_info")
	reconnectedSink := connectionSinkForClientID(t, srv, "alice-reconnect")
	if got := srv.clientSessionID(reconnectedSink); got != sessionID {
		t.Fatalf("reconnected session id = %q, want %q", got, sessionID)
	}
	expectClearAttention(t, ctx, reconnected, "reconnect_after_drop", false)
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "daemon.clients.list.request", "requestId": "clients_after_reconnect"})
	clients := readSessionPayloadForRequest(t, ctx, owner, "daemon.clients.list.response", "clients_after_reconnect")
	found := false
	for _, raw := range clients["sessions"].([]any) {
		entry := raw.(map[string]any)
		if entry["sessionId"] == sessionID {
			found = true
			if entry["accountLabel"] != "Alice Updated" || entry["socketCount"] != float64(1) {
				t.Fatalf("reconnected session summary = %+v", entry)
			}
			perms := sessionPermissionStrings(entry["permissions"])
			if len(perms) != 2 || perms[0] != "daemon.read" || perms[1] != "workspace.read" {
				t.Fatalf("reconnected session permissions = %v", perms)
			}
		}
	}
	if !found {
		t.Fatalf("reconnected session %s not listed: %+v", sessionID, clients)
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.revoke.request", "requestId": "revoke_reconnect", "accountId": accountID,
	})
	_ = readSessionPayloadForRequest(t, ctx, owner, "access.account.revoke.response", "revoke_reconnect")
	closed, _ := waitForWebSocketClose(ctx, reconnected)
	if closed != wsCloseAuthFailed {
		t.Fatalf("revoked reconnect close = %d, want %d", closed, wsCloseAuthFailed)
	}
	srv.cleanupConnection(reconnectedSink)
	srv.cleanupConnection(reconnectedSink)
	if held := servedSinkResources(srv, reconnectedSink); len(held) != 0 {
		t.Fatalf("revoked sink still holds resources after duplicate cleanup: %v", held)
	}
	if _, ok := srv.connectionRegistry.snapshot(reconnectedSink); ok {
		t.Fatal("revoked sink still has a connection context")
	}

	// Reactivate the account; the revoked device key stays refused, while a fresh invitation
	// admits a new device and recovers cleanly.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.upsert_external.request", "requestId": "reactivate_alice",
		"provider": "test", "subject": "alice", "label": "Alice Recovered",
		"permissions": []string{"daemon.read", "workspace.read"}, "allowReactivate": true,
	})
	reactivated := readSessionPayloadForRequest(t, ctx, owner, "access.account.upsert_external.response", "reactivate_alice")
	if reactivated["account"].(map[string]any)["id"] != accountID {
		t.Fatalf("reactivated response = %+v", reactivated)
	}
	oldDevice := startDeviceProofHandshake(t, ctx, wsURL, "alice-reconnect", publicKeyB64, privateKey, nil)
	_, raw, err := oldDevice.Read(ctx)
	if err != nil {
		t.Fatalf("read revoked device refusal: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(raw, &refusal); err != nil || refusal.Reason != "invalid_credential" {
		t.Fatalf("revoked device refusal = %s err=%v", raw, err)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.invitation.create.request", "requestId": "invite_recovered",
		"targetKind": "existing_account", "targetAccountId": accountID, "expiresInMs": 600_000,
	})
	invite := readSessionPayloadForRequest(t, ctx, owner, "access.invitation.create.response", "invite_recovered")
	token, _ := invite["token"].(string)
	newPub, newPriv := newTestDeviceKey(t)
	recovered := dialInviteDeviceWithKey(
		t, ctx, wsURL, "alice-reconnected", token, base64.StdEncoding.EncodeToString(newPub), newPriv,
	)
	readUntilSessionType(t, ctx, recovered, "status", "server_info")
	expectClearAttention(t, ctx, recovered, "recovered_read", false)
	sendSessionFrame(t, ctx, recovered, map[string]any{"type": "ping", "requestId": "recovered_ping"})
	_ = readSessionPayloadForRequest(t, ctx, recovered, "pong", "recovered_ping")
}

func TestAccessControlPasswordRotationRejectsStaleAdmission(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "password-race-owner")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "set_old_password",
		"password": "{{SECRET_old-password-1234}}",
	})
	setOld := readSessionPayloadForRequest(t, ctx, owner, "daemon.auth.password.set.response", "set_old_password")
	if setOld["passwordConfigured"] != true {
		t.Fatalf("set old password response = %+v", setOld)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseAdmission := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseAdmission)
	srv.accessControl.beforeAdmission = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}

	pending, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pending.CloseNow() })
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "password-race-client", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "{{SECRET_old-password-1234}}"},
	})
	if err := pending.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered, "password admission reaches the finalization gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "rotate_password",
		"password": "{{SECRET_new-password-1234}}", "currentPassword": "{{SECRET_old-password-1234}}",
	})
	rotated := readSessionPayloadForRequest(t, ctx, owner, "daemon.auth.password.set.response", "rotate_password")
	if rotated["passwordConfigured"] != true {
		t.Fatalf("rotate password response = %+v", rotated)
	}
	releaseAdmission()

	_, raw, err := pending.Read(ctx)
	if err != nil {
		t.Fatalf("read stale password refusal: %v", err)
	}
	var refusal helloRejectedWire
	if err := json.Unmarshal(raw, &refusal); err != nil {
		t.Fatalf("password refusal frame = %s err=%v", raw, err)
	}
	if refusal.Reason != "incorrect_password" {
		t.Fatalf("password refusal = %+v, want incorrect_password", refusal)
	}

	fresh, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.CloseNow() })
	freshHello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "password-race-fresh", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "password", "password": "{{SECRET_new-password-1234}}"},
	})
	if err := fresh.Write(ctx, websocket.MessageText, freshHello); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, fresh, "status", "server_info")
}

func TestAccessControlStalePolicyCannotEvictNewerAdmissions(t *testing.T) {
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "policy-order-owner")
	firstVictim := dialOpenSession(t, ctx, wsURL, "policy-order-first")

	protectedEntered := make(chan struct{})
	releaseProtected := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseProtected) }) }
	t.Cleanup(release)
	srv.accessControl.beforeApply = func(change *accessChange) {
		effect, ok := change.effect.(policySetEffect)
		if !ok || effect.after.Mode != "protected" {
			return
		}
		once.Do(func() {
			close(protectedEntered)
			<-releaseProtected
		})
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.policy.set.request", "requestId": "protect", "mode": "protected",
	})
	awaitSignal(t, protectedEntered, "older policy change reaches the apply gate")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.policy.set.request", "requestId": "reopen", "mode": "open",
	})
	reopened := readSessionPayloadForRequest(t, ctx, owner, "access.policy.set.response", "reopen")
	if reopened["policy"].(map[string]any)["mode"] != "open" {
		t.Fatalf("reopen response = %+v", reopened)
	}

	newcomer := dialOpenSession(t, ctx, wsURL, "policy-order-newcomer")
	release()
	protected := readSessionPayloadForRequest(t, ctx, owner, "access.policy.set.response", "protect")
	if protected["requestId"] != "protect" {
		t.Fatalf("protected response = %+v", protected)
	}

	// The session admitted after the newer open policy survives the stale replace attempt.
	sendSessionFrame(t, ctx, newcomer, map[string]any{"type": "ping", "requestId": "newcomer_ping"})
	_ = readSessionPayloadForRequest(t, ctx, newcomer, "pong", "newcomer_ping")
	firstClose, _ := waitForWebSocketClose(ctx, firstVictim)
	if firstClose != wsCloseAuthFailed {
		t.Fatalf("first victim close = %d, want %d", firstClose, wsCloseAuthFailed)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "access.status.get.request", "requestId": "policy_final"})
	finalStatus := readSessionPayloadForRequest(t, ctx, owner, "access.status.get.response", "policy_final")
	if finalStatus["policy"].(map[string]any)["mode"] != "open" {
		t.Fatalf("final policy = %+v, want open", finalStatus["policy"])
	}
}

type accountNotificationGateSink struct {
	mu           sync.Mutex
	sends        int
	active       int
	maxActive    int
	firstEntered chan struct{}
	firstOnce    sync.Once
	canceled     chan struct{}
	cancelOnce   sync.Once
	release      chan struct{}
	releaseOnce  sync.Once
}

func newAccountNotificationGateSink() *accountNotificationGateSink {
	return &accountNotificationGateSink{
		firstEntered: make(chan struct{}),
		canceled:     make(chan struct{}),
		release:      make(chan struct{}),
	}
}

func (s *accountNotificationGateSink) releaseFirst() {
	s.releaseOnce.Do(func() { close(s.release) })
}

func (s *accountNotificationGateSink) SendText(ctx context.Context, _ string) error {
	s.mu.Lock()
	s.sends++
	call := s.sends
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if call == 1 {
		s.firstOnce.Do(func() { close(s.firstEntered) })
		select {
		case <-s.release:
		case <-ctx.Done():
			s.cancelOnce.Do(func() { close(s.canceled) })
			<-s.release
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (s *accountNotificationGateSink) SendBinary(context.Context, []byte) error { return nil }
func (s *accountNotificationGateSink) Close(websocket.StatusCode, string) error { return nil }

func (s *accountNotificationGateSink) snapshot() (sends, maxActive int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sends, s.maxActive
}

func attachAccountNotificationSink(t *testing.T, srv *Server, sink frameSink, subscriptionID string) {
	t.Helper()
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.sinkPermissions == nil {
		srv.sinkPermissions = make(map[frameSink][]string)
	}
	srv.connections[sink] = true
	srv.accessSubscriptions[sink] = subscriptionID
	srv.sinkAccountIDs[sink] = "owner"
	srv.sinkPermissions[sink] = authz.OwnerPermissions()
}

func TestAccessControlNotificationCloseCancelsAndWaitsForInFlightSend(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_DISABLE_FILE_OBSERVATION", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	sink := newAccountNotificationGateSink()
	t.Cleanup(sink.releaseFirst)
	attachAccountNotificationSink(t, srv, sink, "sub_close")

	srv.notifyAccessAccountsChanged()
	awaitSignal(t, sink.firstEntered, "account notification send starts")
	closeDone := make(chan error, 1)
	go func() { closeDone <- srv.Close() }()
	awaitSignal(t, sink.canceled, "server close cancels the in-flight account notification")
	select {
	case err := <-closeDone:
		t.Fatalf("Close returned while the account notification was still in flight: %v", err)
	default:
	}
	sink.releaseFirst()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the account notification finished")
	}
	srv.accessControl.notifyMu.Lock()
	running := len(srv.accessControl.notifyRunning)
	pending := len(srv.accessControl.pendingAccounts)
	srv.accessControl.notifyMu.Unlock()
	if running != 0 || pending != 0 {
		t.Fatalf("notification state after Close = running %d, pending %d; want empty", running, pending)
	}
	beforeCloseSends, _ := sink.snapshot()
	srv.notifyAccessAccountsChanged()
	if afterCloseSends, _ := sink.snapshot(); afterCloseSends != beforeCloseSends {
		t.Fatalf("notification started after Close: sends %d -> %d", beforeCloseSends, afterCloseSends)
	}
}

func TestAccessControlNotificationCoalescesPerSinkSerially(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_DISABLE_FILE_OBSERVATION", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	sink := newAccountNotificationGateSink()
	t.Cleanup(sink.releaseFirst)
	attachAccountNotificationSink(t, srv, sink, "sub_coalesce")

	srv.notifyAccessAccountsChanged()
	awaitSignal(t, sink.firstEntered, "first account notification starts")
	srv.notifyAccessAccountsChanged()
	srv.notifyAccessAccountsChanged()
	if sends, _ := sink.snapshot(); sends != 1 {
		t.Fatalf("in-flight notification count = %d, want 1 while the sink is blocked", sends)
	}
	sink.releaseFirst()
	waitForCondition(t, 5*time.Second, func() bool {
		sends, _ := sink.snapshot()
		return sends == 2
	}, "coalesced follow-up account notification")
	waitForCondition(t, 3*time.Second, func() bool {
		srv.accessControl.notifyMu.Lock()
		defer srv.accessControl.notifyMu.Unlock()
		return len(srv.accessControl.notifyRunning) == 0 && len(srv.accessControl.pendingAccounts) == 0
	}, "account notification drain finishes")
	sends, maxActive := sink.snapshot()
	if sends != 2 || maxActive != 1 {
		t.Fatalf("notification sends=%d maxActive=%d, want 2 sends serialized one at a time", sends, maxActive)
	}
}
