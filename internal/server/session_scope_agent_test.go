package server

import (
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestSessionScopeAgentOwnershipAfterReconnect(t *testing.T) {
	clearAdmissionOverrides(t)
	srv, ctx, url := openAuthorizationTestServer(t)
	manager := dialOpenSession(t, ctx, url, "manager")
	dirA, dirB := t.TempDir(), t.TempDir()
	projectA, a, err := srv.store.EnsureWorkspaceForCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	_, b, err := srv.store.EnsureWorkspaceForCwd(dirB)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	agentA := store.AgentRecord{
		ID: "11111111-1111-4111-8111-111111111111", Provider: "pi", Cwd: dirA, WorkspaceID: a.WorkspaceID,
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	agentB := agentA
	agentB.ID, agentB.Cwd, agentB.WorkspaceID = "22222222-2222-4222-8222-222222222222", dirB, b.WorkspaceID
	// A directory shared with A does not establish the missing workspace identity.
	unassigned := agentA
	unassigned.ID, unassigned.WorkspaceID = "33333333-3333-4333-8333-333333333333", ""
	for _, agent := range []store.AgentRecord{agentA, agentB, unassigned} {
		if err := srv.store.UpsertAgent(agent); err != nil {
			t.Fatal(err)
		}
	}
	_, pub, key, device := createAccessTestAccountAndDevice(t, ctx, manager, url, "limited", []string{"workspace.read", "workspace.write"})
	sink := connectionSinkForClientID(t, srv, "limited")
	sessionID := srv.clientSessionID(sink)
	sendSessionFrame(t, ctx, manager, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "set", "sessionId": sessionID,
		"scope": map[string]any{
			"projectIds":   []string{projectA.ProjectID},
			"workspaceIds": []string{a.WorkspaceID},
			"pathPrefixes": []string{dirA},
		},
	})
	if readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", "set")["updated"] != true {
		t.Fatal("scope not applied")
	}
	if err := device.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, sink)
	reconnected := startDeviceProofHandshake(t, ctx, url, "limited", pub, key, nil)
	readUntilSessionType(t, ctx, reconnected, "status", "server_info")
	if srv.clientSessionID(connectionSinkForClientID(t, srv, "limited")) != sessionID {
		t.Fatal("session changed")
	}

	sendSessionFrame(t, ctx, manager, map[string]any{"type": "agent.list.request", "requestId": "all"})
	all := readSessionResponseForRequest(t, ctx, manager, "agent.list.response", "all")
	if got := scopeAgentIDs(all["entries"]); len(got) != 3 {
		t.Fatalf("manager agents = %v", got)
	}
	sendSessionFrame(t, ctx, reconnected, map[string]any{"type": "agent.list.request", "requestId": "subset", "subscribe": map[string]any{}})
	subset := readSessionResponseForRequest(t, ctx, reconnected, "agent.list.response", "subset")
	if got := scopeAgentIDs(subset["entries"]); len(got) != 1 || got[0] != agentA.ID {
		t.Errorf("scoped agents = %v, want A only", got)
	}

	sendSessionFrame(t, ctx, reconnected, map[string]any{"type": "agent.get.request", "requestId": "allowed", "agentId": agentA.ID})
	readSessionResponseForRequest(t, ctx, reconnected, "agent.get.response", "allowed")
	for _, request := range []map[string]any{
		{"type": "agent.get.request", "requestId": "other", "agentId": agentB.ID},
		{"type": "agent.get.request", "requestId": "unassigned", "agentId": unassigned.ID},
		{"type": "agent.import.request", "requestId": "no-target", "providerId": "fixture", "providerHandleId": "missing"},
		{"type": "agent.resume.request", "requestId": "unknown", "handle": map[string]any{"provider": "fixture", "sessionId": "missing"}},
	} {
		id := request["requestId"].(string)
		sendSessionFrame(t, ctx, reconnected, request)
		kind, result := readSessionResponseForTestRequest(t, ctx, reconnected, id)
		if kind != "rpc_error" || result["code"] != "access_denied" {
			t.Errorf("%s = %s %v, want access_denied", id, kind, result["code"])
		}
	}
	for _, rec := range []store.AgentRecord{agentB, unassigned, agentA} {
		sendSessionFrame(t, ctx, manager, map[string]any{
			"type": "agent.update.request", "requestId": rec.ID,
			"agentId": rec.ID, "name": "Updated " + rec.ID,
		})
		readSessionResponseForRequest(t, ctx, manager, "agent.update.response", rec.ID)
	}
	event := readUntilSessionType(t, ctx, reconnected, "agent_update", "")
	agent, _ := event["agent"].(map[string]any)
	if got := agent["id"]; got != agentA.ID {
		t.Errorf("first update = %s, want A", got)
	}
}

func TestSessionScopeAgentEventWithoutStoredRecord(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	dir := t.TempDir()
	_, ws, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	event := map[string]any{"agentId": "44444444-4444-4444-8444-444444444444", "cwd": dir}
	scope := &sessionAccessScope{PathPrefixes: []string{dir}}
	if _, ok := srv.scopeOutboundMessageForScope(scope, "agent_stream", event); !ok {
		t.Fatal("path-only scope dropped a matching directory")
	}
	scope.WorkspaceIDs = []string{ws.WorkspaceID}
	if _, ok := srv.scopeOutboundMessageForScope(scope, "agent_stream", event); ok {
		t.Fatal("workspace scope accepted an event without a workspace ID")
	}
	event["workspaceId"] = ws.WorkspaceID
	if _, ok := srv.scopeOutboundMessageForScope(scope, "agent_stream", event); !ok {
		t.Fatal("workspace scope dropped an event with a matching workspace ID")
	}
}
