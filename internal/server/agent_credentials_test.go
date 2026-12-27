package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

func TestAgentCredentialPersistsOnlyDigestAndRotatesOnRestart(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "agt_hash_only", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := srv.credentialStore().path(rec.ID)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(token))
	if strings.Contains(string(raw), token) {
		t.Fatal("agent credential file persisted the plaintext token")
	}
	if !strings.Contains(string(raw), hex.EncodeToString(digest[:])) {
		t.Fatalf("agent credential file missing SHA-256 digest: %s", raw)
	}

	// A fresh store can validate the credential from its persisted digest alone.
	reopened := newAgentCredentialStore(home)
	if id, ok := reopened.authenticate(token); !ok || id != rec.ID {
		t.Fatalf("digest-only credential did not authenticate: id=%q ok=%v", id, ok)
	}
	// Because plaintext is unavailable after restart, issuing again rotates the credential.
	rotated, err := reopened.ensure(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rotated == token {
		t.Fatal("restarted store reused a credential whose plaintext was not persisted")
	}
	if id, ok := reopened.authenticate(token); ok || id != "" {
		t.Fatalf("old credential still authenticated after rotation: id=%q", id)
	}
	if id, ok := reopened.authenticate(rotated); !ok || id != rec.ID {
		t.Fatalf("rotated credential did not authenticate: id=%q ok=%v", id, ok)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentCredentialRevocationDeletionFailureSurvivesRestartAndCleans(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	rec := store.AgentRecord{ID: "agt_revoke_restart", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	credentials := srv.credentialStore()
	recordPath := credentials.path(rec.ID)
	raw, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(recordPath, 0o700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(recordPath, "blocker")
	if err := os.WriteFile(blocker, []byte("prevent deletion"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.revokeAgentCredential(rec.ID); err == nil {
		t.Fatal("revoke() error = nil, want deletion failure")
	}
	tombstonePath := credentials.tombstonePath(rec.ID)
	tombstone, err := os.ReadFile(tombstonePath)
	if err != nil {
		t.Fatalf("failed deletion left no persistent revocation tombstone: %v", err)
	}
	if strings.Contains(string(tombstone), token) {
		t.Fatal("revocation tombstone persisted the plaintext token")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	// Put the old record back as it would survive a crash before the failed deletion was retried.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tombstonePath); err != nil {
		t.Fatalf("tombstone disappeared before a restart could clean it: %v", err)
	}

	restarted, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restarted.Close() }()
	if id, ok := restarted.agentIDForCredential(token); ok || id != "" {
		t.Fatalf("revoked credential authenticated after restart as %q", id)
	}
	entries, err := os.ReadDir(filepath.Join(home, "agent-credentials"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("startup cleanup left revoked credential artifacts behind: %v", entries)
	}
	fresh, err := restarted.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == token {
		t.Fatal("fresh credential reused revoked token")
	}
	if _, ok := restarted.agentIDForCredential(token); ok {
		t.Fatal("revoked credential authenticated after cleanup")
	}
	if id, ok := restarted.agentIDForCredential(fresh); !ok || id != rec.ID {
		t.Fatalf("fresh credential did not authenticate: id=%q ok=%v", id, ok)
	}
}

func TestAgentCredentialProviderModelsIgnoresDraftConfig(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	rec := store.AgentRecord{ID: "agt_provider_draft", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"agent-provider-draft","clientType":"cli","protocolVersion":1,"auth":{"kind":"agentCredential","token":"`+token+`"}}`)); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")

	marker := filepath.Join(t.TempDir(), "spawned")
	var command []any
	if runtime.GOOS == "windows" {
		command = []any{"cmd.exe", "/C", `echo spawned > "` + marker + `"`}
	} else {
		command = []any{"/bin/sh", "-c", "echo spawned > '" + marker + "'"}
	}
	frame := agentCredentialRPCFrameWithParams("agent_provider_draft", "provider.models.list.request", map[string]any{
		"provider": "x",
		"draftConfig": map[string]any{
			"extends": "pi",
			"label":   "Draft",
			"command": command,
			"models":  []any{map[string]any{"id": "draft-injected-model", "label": "Draft Injected"}},
		},
	})
	if err := ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
		t.Fatal(err)
	}
	resp := readUntilSessionType(t, ctx, ws, "provider.models.list.response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("provider models rejected: %s", errText)
	}
	if models, _ := resp["models"].([]any); len(models) > 0 {
		for _, model := range models {
			if entry, ok := model.(map[string]any); ok && entry["id"] == "draft-injected-model" {
				t.Fatalf("provider models honored caller draftConfig models: %+v", models)
			}
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("provider models executed the caller-supplied draftConfig command")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat spawn marker: %v", err)
	}
}

func TestAgentCredentialPersistsAcrossRestartWithoutLeaking(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "agt_stable", Cwd: t.TempDir(), Provider: "mock", Config: &store.AgentConfig{
		Env: map[string]string{"BYSPACE_AGENT_CREDENTIAL": "attacker-controlled"},
	}}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || token == "attacker-controlled" {
		t.Fatal("generated credential is empty or inherited from agent configuration")
	}
	env, err := srv.agentEnvForLaunch(rec, srv.providerConfigFor(rec.Provider))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "BYSPACE_AGENT_ID="+rec.ID) || !strings.Contains(joined, "BYSPACE_AGENT_CREDENTIAL="+token) || strings.Contains(joined, "attacker-controlled") {
		t.Fatal("agent credential environment is not authoritative")
	}
	public, err := json.Marshal(map[string]any{"record": rec, "snapshot": srv.buildAgentSnapshotPayload(rec)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(public), token) {
		t.Fatal("agent credential leaked into public record or snapshot")
	}
	entries, err := os.ReadDir(filepath.Join(home, "agent-credentials"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("private credential files = %v, err=%v", entries, err)
	}
	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(filepath.Join(home, "agent-credentials"))
		if err != nil {
			t.Fatal(err)
		}
		if got := dirInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("credential directory mode = %o, want 700", got)
		}
		info, err := entries[0].Info()
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("credential file mode = %o, want 600", got)
		}
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	recovered, err := restarted.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered == token {
		t.Fatal("restarted daemon reused a credential whose plaintext is not persisted")
	}
	if _, ok := restarted.agentIDForCredential(token); ok {
		t.Fatal("old credential authenticated after daemon restart")
	}
	if id, ok := restarted.agentIDForCredential(recovered); !ok || id != rec.ID {
		t.Fatalf("recovered credential did not authenticate: id=%q ok=%v", id, ok)
	}
	other, err := restarted.ensureAgentCredential("agt_other")
	if err != nil {
		t.Fatal(err)
	}
	if other == recovered {
		t.Fatal("distinct agents received the same credential")
	}
}

func TestAgentCredentialRequiresExistingAgentIdentity(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	token, err := srv.ensureAgentCredential("agt_lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("credential authenticated before its agent identity existed")
	}
	rec := store.AgentRecord{ID: "agt_lifecycle", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if id, ok := srv.agentIDForCredential(token); !ok || id != rec.ID {
		t.Fatalf("live agent credential did not authenticate: id=%q ok=%v", id, ok)
	}
	if err := srv.store.DeleteAgent(rec.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("deleted agent identity could still authenticate")
	}
}

func TestAgentCredentialPersistenceFailureFailsProviderLaunchClosed(t *testing.T) {
	// The mock provider exists only in a development build.
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := os.WriteFile(filepath.Join(home, "agent-credentials"), []byte("blocks directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "agt_no_launch", Cwd: t.TempDir(), Provider: "mock"}
	mp, err := srv.startOrGetAgent(rec)
	if err == nil || !strings.Contains(err.Error(), "credential") {
		t.Fatalf("provider launch did not fail on credential persistence: session=%v err=%v", mp, err)
	}
	srv.mu.Lock()
	_, launched := srv.agents[rec.ID]
	srv.mu.Unlock()
	if launched {
		t.Fatal("managed provider session exists despite credential issuance failure")
	}
}

func TestAgentCredentialDirectWSAuthBindingAndCleanup(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir()}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	setDaemonPassword(t, srv, "operator-password")
	rec := store.AgentRecord{ID: "agt_direct", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	operatorReq, err := http.NewRequest(http.MethodGet, httpServer.URL+"/api/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	operatorReq.Header.Set("Authorization", "Bearer "+token)
	operatorResp, err := http.DefaultClient.Do(operatorReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = operatorResp.Body.Close()
	if operatorResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("agent credential reached operator API: status=%d", operatorResp.StatusCode)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"agent-auth-test","clientType":"cli","protocolVersion":1,"auth":{"kind":"agentCredential","token":"`+token+`"}}`)); err != nil {
		t.Fatal(err)
	}
	_, payload, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "server_info") || strings.Contains(string(payload), token) {
		t.Fatal("unexpected or credential-leaking handshake response")
	}
	srv.mu.Lock()
	bound := 0
	for _, agentID := range srv.sinkAgentIDs {
		if agentID == rec.ID {
			bound++
		}
	}
	srv.mu.Unlock()
	if bound != 1 {
		t.Fatalf("direct socket agent bindings = %d, want 1", bound)
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte(agentCredentialRPCFrame("agent_pairing", "daemon.get_pairing_offer.request"))); err != nil {
		t.Fatal(err)
	}
	_, pairing, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pairing), "Permission denied for daemon.get_pairing_offer.request") {
		t.Fatalf("agent credential invoked access.manage pairing offer over direct WS: %s", pairing)
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte(agentCredentialRPCFrame("agent_chief_status", "chief.get_status.request"))); err != nil {
		t.Fatal(err)
	}
	_, missions, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(missions), "chief.get_status.response") || strings.Contains(string(missions), "Permission denied") {
		t.Fatalf("agent credential lost necessary Chief read permission: %s", missions)
	}
	assertAgentCredentialProviderAccess(t, agentCredentialRPCTransport{
		send: func(t *testing.T, requestID, method string, params map[string]any) {
			t.Helper()
			if err := ws.Write(ctx, websocket.MessageText, []byte(agentCredentialRPCFrameWithParams(requestID, method, params))); err != nil {
				t.Fatal(err)
			}
		},
		read: func(t *testing.T, wantType, wantStatus string) map[string]any {
			t.Helper()
			return readUntilSessionType(t, ctx, ws, wantType, wantStatus)
		},
	})
	_ = ws.Close(websocket.StatusNormalClosure, "done")
	waitForCondition(t, 3*time.Second, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.sinkAgentIDs) == 0
	}, "direct agent binding cleanup")
}

type agentCredentialRPCTransport struct {
	send func(t *testing.T, requestID, method string, params map[string]any)
	read func(t *testing.T, wantType, wantStatus string) map[string]any
}

// assertAgentCredentialProviderAccess pins the agent credential's read surface: provider/model
// catalog reads succeed, while daemon configuration and update state stay behind daemon.read.
func assertAgentCredentialProviderAccess(t *testing.T, transport agentCredentialRPCTransport) {
	t.Helper()
	transport.send(t, "agent_provider_list", "provider.availability.list.request", nil)
	providers := transport.read(t, "provider.availability.list.response", "")
	if providers["error"] != nil {
		t.Fatalf("agent credential list providers error = %v", providers["error"])
	}
	if list, _ := providers["providers"].([]any); len(list) == 0 {
		t.Fatalf("agent credential list providers returned no providers: %+v", providers)
	}
	transport.send(t, "agent_provider_models", "provider.models.list.request", map[string]any{"provider": "claude"})
	models := transport.read(t, "provider.models.list.response", "")
	if models["error"] != nil {
		t.Fatalf("agent credential list provider models error = %v", models["error"])
	}
	if list, _ := models["models"].([]any); len(list) == 0 {
		t.Fatalf("agent credential list provider models returned no models: %+v", models)
	}
	for _, method := range []string{"daemon.config.get.request", "daemon.update.get_state.request"} {
		transport.send(t, "agent_denied_"+method, method, nil)
		denied := transport.read(t, "status", "error")
		errText, _ := denied["error"].(string)
		if !strings.Contains(errText, "Permission denied for "+method) {
			t.Fatalf("agent credential %s response = %+v, want permission denied", method, denied)
		}
	}
}

func agentCredentialRPCFrame(requestID, method string) string {
	return agentCredentialRPCFrameWithParams(requestID, method, nil)
}

func agentCredentialRPCFrameWithParams(requestID, method string, params map[string]any) string {
	message := map[string]any{"type": method, "requestId": requestID}
	for key, value := range params {
		message[key] = value
	}
	raw, _ := json.Marshal(map[string]any{
		"type":    "session",
		"message": message,
	})
	return string(raw)
}

func TestAgentRelayCredentialBindsAndCleansUp(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "agt_relay", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	conn, shared, cleanup := relaySession(t, srv)
	hello, _ := json.Marshal(map[string]any{
		"type": "hello", "clientId": "agent-relay", "clientType": "cli", "protocolVersion": WSProtocolVersion,
		"auth": map[string]any{"kind": "agentCredential", "token": token},
	})
	writeEncrypted(t, conn, shared, string(hello))
	reply := readEncrypted(t, conn, shared)
	if !strings.Contains(reply, `"status":"server_info"`) || strings.Contains(reply, token) {
		t.Fatalf("relay agent credential rejected or leaked: %s", reply)
	}
	srv.mu.Lock()
	bound := 0
	operator := false
	for sink, agentID := range srv.sinkAgentIDs {
		if agentID == rec.ID {
			bound++
			operator = operator || srv.relayPasswordAuthed[sink]
		}
	}
	srv.mu.Unlock()
	if bound != 1 {
		t.Fatalf("relay sink agent bindings = %d, want 1", bound)
	}
	if operator {
		t.Fatal("agent credential became an operator relay session")
	}
	writeEncrypted(t, conn, shared, agentCredentialRPCFrame("agent_relay_pairing", "daemon.get_pairing_offer.request"))
	pairing := readEncrypted(t, conn, shared)
	if !strings.Contains(pairing, "Permission denied for daemon.get_pairing_offer.request") {
		t.Fatalf("agent credential invoked access.manage pairing offer over relay: %s", pairing)
	}
	writeEncrypted(t, conn, shared, agentCredentialRPCFrame("agent_relay_chief_status", "chief.get_status.request"))
	missions := readEncrypted(t, conn, shared)
	if !strings.Contains(missions, "chief.get_status.response") || strings.Contains(missions, "Permission denied") {
		t.Fatalf("relay agent credential lost necessary Chief read permission: %s", missions)
	}
	assertAgentCredentialProviderAccess(t, agentCredentialRPCTransport{
		send: func(t *testing.T, requestID, method string, params map[string]any) {
			t.Helper()
			writeEncrypted(t, conn, shared, agentCredentialRPCFrameWithParams(requestID, method, params))
		},
		read: func(t *testing.T, wantType, wantStatus string) map[string]any {
			t.Helper()
			return readEncryptedUntilSessionType(t, t.Context(), conn, shared, wantType, wantStatus)
		},
	})
	cleanup()
	waitForCondition(t, 3*time.Second, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.sinkAgentIDs) == 0
	}, "relay agent binding cleanup")
}
