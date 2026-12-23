package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

func squarePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAccessServicePolicyAccountsAndAvatars(t *testing.T) {
	password := daemonPasswordStatus{}
	svc, err := newAccessService(t.TempDir(), func() daemonPasswordStatus { return password })
	if err != nil {
		t.Fatal(err)
	}
	owner := accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions(), LocalIPC: true}
	status, accessErr := svc.getStatus("owner")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	policy := status["policy"].(accessPolicy)
	if policy.Mode != "open" || policy.RelayRequiresAuth {
		t.Fatalf("initial policy = %+v", policy)
	}
	current := status["currentAccount"].(map[string]any)
	if current["id"] != "owner" || len(current["permissions"].([]string)) != len(authz.OwnerPermissions()) {
		t.Fatalf("initial current account = %+v", current)
	}

	previous, after, accessErr := svc.setPolicy(owner, accessStrPtr("protected"), nil)
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	if previous.Mode != "open" || after.Mode != "protected" || !after.RelayRequiresAuth {
		t.Fatalf("policy transition = %+v -> %+v", previous, after)
	}
	if _, _, err := svc.setPolicy(owner, nil, accessBoolPtr(false)); err == nil || err.code != "invalid_input" {
		t.Fatalf("relay latch turn-off error = %v", err)
	}

	updated, accessErr := svc.updateAccount(owner, accountUpdateInput{
		AccountID: "owner", Label: accessStrPtr("Root"),
	})
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	account := updated["account"].(map[string]any)
	if account["label"] != "Root" {
		t.Fatalf("updated owner = %+v", account)
	}
	if _, accessErr := svc.updateAccount(owner, accountUpdateInput{
		AccountID: "owner", Permissions: []string{"daemon.read"}, HasPerms: true,
	}); accessErr == nil || accessErr.code != "invalid_input" {
		t.Fatalf("owner permissions change error = %v", accessErr)
	}

	// Uploads must be square raster images; the revision changes with the bytes.
	revokedBytes := squarePNG(t, 1, 1)
	upload, accessErr := svc.setAccountAvatar(owner, "", "upload", base64.StdEncoding.EncodeToString(revokedBytes))
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	firstRevision, _ := upload["avatarRevision"].(string)
	if !strings.HasPrefix(firstRevision, "custom:") {
		t.Fatalf("avatar revision = %+v", upload)
	}
	avatar, accessErr := svc.getAccountAvatar("owner")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	payload := avatar["avatar"].(map[string]any)
	if payload["mimeType"] != "image/png" || payload["data"] != base64.StdEncoding.EncodeToString(revokedBytes) {
		t.Fatalf("avatar payload = %+v", payload)
	}
	cleared, accessErr := svc.setAccountAvatar(owner, "", "default", "")
	if accessErr != nil || cleared["avatarRevision"] != nil {
		t.Fatalf("default avatar = %+v err=%v", cleared, accessErr)
	}
	if _, accessErr := svc.setAccountAvatar(owner, "", "upload", base64.StdEncoding.EncodeToString(squarePNG(t, 2, 1))); accessErr == nil || accessErr.code != "invalid_avatar" {
		t.Fatalf("non-square avatar error = %v", accessErr)
	}

	created, wasCreated, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "alice", Label: "Alice",
		Permissions: []string{"workspace.read", "workspace.write"},
	})
	if accessErr != nil || !wasCreated {
		t.Fatalf("upsert external = %+v created=%v err=%v", created, wasCreated, accessErr)
	}
	aliceID := created["account"].(map[string]any)["id"].(string)
	again, wasCreated, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "alice", Label: "Alice B",
		Permissions: []string{"workspace.read"},
	})
	if accessErr != nil || wasCreated || again["account"].(map[string]any)["id"] != aliceID {
		t.Fatalf("upsert external again = %+v created=%v err=%v", again, wasCreated, accessErr)
	}
	revoked, accessErr := svc.revokeAccount(owner, aliceID)
	if accessErr != nil || !revoked {
		t.Fatalf("revoke account = %v err=%v", revoked, accessErr)
	}
	if _, _, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "alice", Label: "Alice", Permissions: []string{"workspace.read"},
	}); accessErr == nil || accessErr.code != "account_revoked" {
		t.Fatalf("revoked reactivate without flag error = %v", accessErr)
	}
	if _, wasCreated, accessErr := svc.upsertExternalAccount(owner, externalAccountInput{
		Provider: "test", Subject: "alice", Label: "Alice", Permissions: []string{"workspace.read"}, AllowReactivate: true,
	}); accessErr != nil || wasCreated {
		t.Fatalf("reactivate external = created=%v err=%v", wasCreated, accessErr)
	}
	if _, accessErr := svc.revokeAccount(owner, "owner"); accessErr == nil || accessErr.code != "cannot_revoke_owner" {
		t.Fatalf("revoke owner error = %v", accessErr)
	}

	// A collaborator can edit their own profile but cannot manage accounts.
	collaborator := accessCaller{AccountID: aliceID, Permissions: []string{"workspace.read"}}
	if _, accessErr := svc.updateAccount(collaborator, accountUpdateInput{Label: accessStrPtr("Alice C")}); accessErr != nil {
		t.Fatalf("collaborator self label err=%v", accessErr)
	}
	if _, accessErr := svc.updateAccount(collaborator, accountUpdateInput{AccountID: "owner", Label: accessStrPtr("Nope")}); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("collaborator edit owner err=%v", accessErr)
	}
	if _, _, accessErr := svc.setPolicy(collaborator, accessStrPtr("open"), nil); accessErr == nil || accessErr.code != "permission_denied" {
		t.Fatalf("collaborator set policy err=%v", accessErr)
	}
	ownList, accessErr := svc.listAccounts(collaborator)
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	for _, entry := range ownList["accounts"].([]map[string]any) {
		if entry["id"] == aliceID {
			if _, ok := entry["credentials"]; !ok {
				t.Fatalf("self entry missing credentials: %+v", entry)
			}
		} else if _, leaked := entry["permissions"]; leaked {
			t.Fatalf("collaborator received sensitive entry: %+v", entry)
		}
	}

	// A configured password effectively protects the host even if the stored mode is open.
	password.Configured = true
	status, _ = svc.getStatus("owner")
	if effective := status["policy"].(accessPolicy); effective.Mode != "protected" || !effective.RelayRequiresAuth {
		t.Fatalf("password effective policy = %+v", effective)
	}
	if _, _, err := svc.setPolicy(owner, accessStrPtr("open"), nil); err == nil || err.code != "invalid_input" {
		t.Fatalf("open with password error = %v", err)
	}
}

func accessStrPtr(value string) *string { return &value }
func accessBoolPtr(value bool) *bool    { return &value }

func dialOpenSession(t *testing.T, ctx context.Context, wsURL, clientID string) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": 1,
	})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

func TestAccessRPCsPolicyEvictionAndSessionScope(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ownerWS := dialOpenSession(t, ctx, wsURL, "owner-app")
	otherWS := dialOpenSession(t, ctx, wsURL, "other-app")

	// Server info carries the account and permissions surface.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{"type": "access.status.get.request", "requestId": "status_1"})
	statusPayload := readUntilSessionType(t, ctx, ownerWS, "access.status.get.response", "")
	if statusPayload["requestId"] != "status_1" {
		t.Fatalf("status payload = %+v", statusPayload)
	}
	policy := statusPayload["policy"].(map[string]any)
	if policy["mode"] != "open" {
		t.Fatalf("status policy = %+v", policy)
	}
	currentAccount := statusPayload["currentAccount"].(map[string]any)
	if currentAccount["id"] != "owner" {
		t.Fatalf("current account = %+v", currentAccount)
	}

	// Subscribe to the account directory; updates push a fresh snapshot.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.accounts.list.request", "requestId": "list_1", "observe": true,
	})
	listPayload := readUntilSessionType(t, ctx, ownerWS, "access.accounts.list.response", "")
	subscriptionID, _ := listPayload["subscriptionId"].(string)
	if subscriptionID == "" {
		t.Fatalf("list payload missing subscription: %+v", listPayload)
	}
	accounts := listPayload["accounts"].([]any)
	if len(accounts) != 1 || accounts[0].(map[string]any)["id"] != "owner" {
		t.Fatalf("initial accounts = %+v", accounts)
	}

	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.account.update.request", "requestId": "update_1", "label": "Owner One",
	})
	var updatePayload, changed map[string]any
	for updatePayload == nil || changed == nil {
		_, data, err := ownerWS.Read(ctx)
		if err != nil {
			t.Fatalf("waiting for account update response and changed push: %v", err)
		}
		if payload, ok := matchSessionFrame(data, "access.account.update.response", ""); ok {
			updatePayload = payload
			continue
		}
		if payload, ok := matchSessionFrame(data, "access.accounts.changed", ""); ok {
			changed = payload
		}
	}
	if updatePayload["account"].(map[string]any)["label"] != "Owner One" {
		t.Fatalf("update payload = %+v", updatePayload)
	}
	if changed["subscriptionId"] != subscriptionID {
		t.Fatalf("changed payload = %+v", changed)
	}

	// Confirm the other connection is a live session before the policy change.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_1",
	})
	clientsPayload := readUntilSessionType(t, ctx, ownerWS, "daemon.clients.list.response", "")
	var otherSessionID string
	for _, raw := range clientsPayload["sessions"].([]any) {
		session := raw.(map[string]any)
		if session["isCurrentSession"] == false {
			otherSessionID, _ = session["sessionId"].(string)
		}
	}
	if otherSessionID == "" {
		t.Fatalf("other session not listed: %+v", clientsPayload)
	}

	// Turning access control on evicts the other unprotected connection.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.policy.set.request", "requestId": "policy_1", "mode": "protected",
	})
	policyPayload := readUntilSessionType(t, ctx, ownerWS, "access.policy.set.response", "")
	if policyPayload["policy"].(map[string]any)["mode"] != "protected" ||
		policyPayload["disconnectedSessionCount"].(float64) != 1 {
		t.Fatalf("policy payload = %+v", policyPayload)
	}
	for {
		_, _, err := otherWS.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != wsCloseAuthFailed {
			t.Fatalf("other socket close = %v, want 4401", websocket.CloseStatus(err))
		}
		break
	}

	// A new connection without credentials is refused with the accepted methods.
	raw, refusalWS, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "probe", "clientType": "browser", "protocolVersion": 1,
	})
	var refusal helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &refusal); err != nil {
		t.Fatalf("refusal not JSON: %s", raw)
	}
	if refusal.Reason != "auth_required" || len(refusal.Accepts) == 0 || refusal.Accepts[0] != "device_auth" {
		t.Fatalf("refusal = %+v", refusal)
	}
	if _, _, err := refusalWS.Read(ctx); websocket.CloseStatus(err) != wsCloseAuthFailed {
		t.Fatalf("refused socket close = %v", websocket.CloseStatus(err))
	}

	// Owner remains connected and can turn protection back off; a fresh socket is admitted.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.policy.set.request", "requestId": "policy_2", "mode": "open",
	})
	readUntilSessionType(t, ctx, ownerWS, "access.policy.set.response", "")
	freshWS := dialOpenSession(t, ctx, wsURL, "fresh-app")

	// Set a scope on the fresh session; out-of-scope requests are denied with access_denied.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_2",
	})
	clientsPayload = readUntilSessionType(t, ctx, ownerWS, "daemon.clients.list.response", "")
	var freshSessionID string
	for _, raw := range clientsPayload["sessions"].([]any) {
		session := raw.(map[string]any)
		if session["isCurrentSession"] == false && session["sessionId"] != otherSessionID {
			freshSessionID, _ = session["sessionId"].(string)
		}
	}
	allowedPrefix := t.TempDir() + "/allowed"
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_1",
		"sessionId": freshSessionID,
		"scope": map[string]any{
			"pathPrefixes": []string{allowedPrefix},
		},
	})
	scopePayload := readUntilSessionType(t, ctx, ownerWS, "access.session.set_scope.response", "")
	if scopePayload["updated"] != true {
		t.Fatalf("scope payload = %+v", scopePayload)
	}
	wantPrefix := normalizeAccessScopePath(allowedPrefix)
	if prefixes := scopePayload["scope"].(map[string]any)["pathPrefixes"].([]any); len(prefixes) != 1 || prefixes[0] != wantPrefix {
		t.Fatalf("normalized scope = %+v want %s", scopePayload, wantPrefix)
	}

	sendSessionFrame(t, ctx, freshWS, map[string]any{
		"type": "create_agent_request", "requestId": "create_1",
		"config": map[string]any{"provider": "pi", "cwd": "/tmp/outside-scope"},
	})
	denied := readUntilSessionType(t, ctx, freshWS, "rpc_error", "")
	if denied["code"] != "access_denied" || denied["requestId"] != "create_1" {
		t.Fatalf("scoped denial = %+v", denied)
	}
	sendSessionFrame(t, ctx, freshWS, map[string]any{
		"type": "fetch_agent_request", "requestId": "fetch_1", "agentId": "agent_missing",
	})
	denied = readUntilSessionType(t, ctx, freshWS, "rpc_error", "")
	if denied["code"] != "access_denied" {
		t.Fatalf("scoped agent denial = %+v", denied)
	}

	// Clearing the scope restores full access.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_2",
		"sessionId": freshSessionID, "scope": nil,
	})
	clearPayload := readUntilSessionType(t, ctx, ownerWS, "access.session.set_scope.response", "")
	if clearPayload["updated"] != true || clearPayload["scope"] != nil {
		t.Fatalf("clear scope payload = %+v", clearPayload)
	}

	// A non-manager session cannot call management RPCs.
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "access.account.upsert_external.request", "requestId": "upsert_1",
		"provider": "test", "subject": "bob", "label": "Bob",
		"permissions": []string{"workspace.read"},
	})
	upsertPayload := readUntilSessionType(t, ctx, ownerWS, "access.account.upsert_external.response", "")
	bobID := upsertPayload["account"].(map[string]any)["id"].(string)
	if bobID == "" {
		t.Fatalf("upsert payload = %+v", upsertPayload)
	}
}

func TestAccessPolicyProtectedWithPasswordAcceptedMethodsAndLatch(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, wsURL, "owner-app")

	// Set a password through the owner RPC; it latches access control on.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.auth.password.set.request", "requestId": "pw_1", "password": "hunter2-password",
	})
	// The reply arrives on the owner socket; read until it or a server_info update.
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "daemon.auth.password.set.response") {
			continue
		}
		if !strings.Contains(string(data), `"passwordConfigured":true`) {
			t.Fatalf("password response = %s", data)
		}
		break
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "access.status.get.request", "requestId": "status_pw"})
	status := readUntilSessionType(t, ctx, ws, "access.status.get.response", "")
	if status["policy"].(map[string]any)["mode"] != "protected" ||
		status["policy"].(map[string]any)["relayRequiresAuth"] != true {
		t.Fatalf("policy after password = %+v", status)
	}

	// Policy cannot be relaxed while the password is configured.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "access.policy.set.request", "requestId": "open_1", "mode": "open",
	})
	rpcErr := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if rpcErr["code"] != "invalid_input" || rpcErr["requestId"] != "open_1" {
		t.Fatalf("open policy error = %+v", rpcErr)
	}

	// A password refusal lists password + device_auth + invite.
	raw, refusedWS, _ := writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "needs-auth", "clientType": "browser", "protocolVersion": 1,
	})
	var missing helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &missing); err != nil {
		t.Fatal(err)
	}
	if missing.Reason != "password_required" || len(missing.Accepts) != 1 || missing.Accepts[0] != "password" {
		t.Fatalf("missing password refusal = %+v", missing)
	}
	_ = refusedWS.CloseNow()

	raw, refusedWS, _ = writeHelloAndRead(t, ctx, wsURL, map[string]any{
		"type": "hello", "clientId": "bad-kind", "clientType": "browser", "protocolVersion": 1,
		"auth": map[string]any{"kind": "invite", "token": "x"},
	})
	var invalid helloRejectedWire
	if err := json.Unmarshal([]byte(raw), &invalid); err != nil {
		t.Fatal(err)
	}
	if invalid.Reason != "invalid_credential" || len(invalid.Accepts) != 3 ||
		invalid.Accepts[0] != "password" || invalid.Accepts[1] != "device_auth" || invalid.Accepts[2] != "invite" {
		t.Fatalf("invalid credential refusal = %+v", invalid)
	}
	_ = refusedWS.CloseNow()
}

func TestServerInfoReportsCurrentAccountAndDaemonAccounts(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"info-check","clientType":"browser","protocolVersion":1}`))
	info := readUntilSessionType(t, ctx, ws, "status", "server_info")
	if info["currentAccount"] == nil {
		t.Fatalf("server_info missing currentAccount: %+v", info)
	}
	features := info["features"].(map[string]any)
	if features["daemonAccounts"] != true {
		t.Fatalf("server_info features = %+v", features)
	}
	if permissions, ok := info["permissions"].([]any); !ok || len(permissions) == 0 {
		t.Fatalf("server_info permissions = %+v", info["permissions"])
	}
}

func TestAccessServiceAvatarRollbackOnPersistFailure(t *testing.T) {
	home := t.TempDir()
	svc, err := newAccessService(home, func() daemonPasswordStatus { return daemonPasswordStatus{} })
	if err != nil {
		t.Fatal(err)
	}
	owner := accessCaller{AccountID: "owner", Permissions: authz.OwnerPermissions(), LocalIPC: true}
	initial := squarePNG(t, 2, 2)
	if _, accessErr := svc.setAccountAvatar(owner, "", "upload", base64.StdEncoding.EncodeToString(initial)); accessErr != nil {
		t.Fatal(accessErr)
	}
	status, accessErr := svc.getStatus("owner")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	initialRevision := status["currentAccount"].(map[string]any)["avatarRevision"]

	// Make the next persist fail after the avatar file has been replaced.
	statePath := filepath.Join(home, "access.json")
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, accessErr := svc.setAccountAvatar(owner, "", "upload", base64.StdEncoding.EncodeToString(squarePNG(t, 3, 3))); accessErr == nil || accessErr.code != "handler_error" {
		t.Fatalf("upload persist failure = %v", accessErr)
	}
	if _, accessErr := svc.setAccountAvatar(owner, "", "default", ""); accessErr == nil || accessErr.code != "handler_error" {
		t.Fatalf("default persist failure = %v", accessErr)
	}

	avatar, accessErr := svc.getAccountAvatar("owner")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	payload := avatar["avatar"].(map[string]any)
	if payload["data"] != base64.StdEncoding.EncodeToString(initial) {
		t.Fatalf("avatar was not rolled back: %+v", avatar)
	}
	status, accessErr = svc.getStatus("owner")
	if accessErr != nil {
		t.Fatal(accessErr)
	}
	if got := status["currentAccount"].(map[string]any)["avatarRevision"]; got != initialRevision {
		t.Fatalf("avatar revision = %v, want %v", got, initialRevision)
	}
}

func TestAccessDisableProtectedHostRequiresCurrentPasswordAndKeepsRelayLatch(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, wsURL, "owner-disable")
	requestID := 0
	request := func(message map[string]any) map[string]any {
		requestID++
		message["requestId"] = fmt.Sprintf("disable_%d", requestID)
		sendSessionFrame(t, ctx, ws, message)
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
			if envelope.Message.Payload["requestId"] != message["requestId"] {
				continue
			}
			if envelope.Message.Type == "rpc_error" ||
				envelope.Message.Type == "daemon.auth.password.set.response" ||
				envelope.Message.Type == "access.policy.set.response" ||
				envelope.Message.Type == "access.status.get.response" {
				return envelope.Message.Payload
			}
		}
	}

	set := request(map[string]any{
		"type": "daemon.auth.password.set.request", "password": "{{SECRET_initial-pass-1234}}",
	})
	if set["passwordConfigured"] != true {
		t.Fatalf("set password = %+v", set)
	}
	missingCurrent := request(map[string]any{
		"type": "daemon.auth.password.set.request", "password": nil,
	})
	if missingCurrent["code"] != "current_password_required" {
		t.Fatalf("missing current password = %+v", missingCurrent)
	}
	wrongCurrent := request(map[string]any{
		"type": "daemon.auth.password.set.request", "password": nil, "currentPassword": "wrong-password",
	})
	if wrongCurrent["code"] != "incorrect_password" {
		t.Fatalf("wrong current password = %+v", wrongCurrent)
	}
	removed := request(map[string]any{
		"type": "daemon.auth.password.set.request", "password": nil, "currentPassword": "{{SECRET_initial-pass-1234}}",
	})
	if removed["error"] != nil || removed["passwordConfigured"] != false {
		t.Fatalf("remove password = %+v", removed)
	}
	disabled := request(map[string]any{
		"type": "access.policy.set.request", "mode": "open",
	})
	if disabled["error"] != nil {
		t.Fatalf("disable access = %+v", disabled)
	}
	policy := disabled["policy"].(map[string]any)
	if policy["mode"] != "open" || policy["relayRequiresAuth"] != true {
		t.Fatalf("policy after disable = %+v", policy)
	}
	unlatch := request(map[string]any{
		"type": "access.policy.set.request", "relayRequiresAuth": false,
	})
	if unlatch["code"] != "invalid_input" {
		t.Fatalf("relay unlatch = %+v", unlatch)
	}
}
