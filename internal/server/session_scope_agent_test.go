package server

import (
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestSessionScopeAgentOwnershipAfterReconnect(t *testing.T) {
	testScopedAgentOwnership(t, false)
}

func TestSessionScopeScheduledWorkspaceAfterReconnect(t *testing.T) {
	testScopedAgentOwnership(t, true)
}

func testScopedAgentOwnership(t *testing.T, sharedCheckout bool) {
	t.Helper()
	clearAdmissionOverrides(t)
	srv, ctx, url := openAuthorizationTestServer(t)
	manager := dialOpenSession(t, ctx, url, "manager")
	dirA, dirB := t.TempDir(), t.TempDir()
	projectA, a, err := srv.store.EnsureWorkspaceForCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	// The ordinary case targets a different directory. The scheduled case shares
	// the allowed directory but has no grant for the inferred ordinary Workspace.
	var b store.WorkspaceRecord
	if sharedCheckout {
		dirB = dirA
		a, err = srv.store.CreateScheduledLocalWorkspace(dirA, "run-a")
		if err != nil {
			t.Fatal(err)
		}
		b, err = srv.store.CreateScheduledLocalWorkspace(dirB, "run-b")
	} else {
		_, b, err = srv.store.EnsureWorkspaceForCwd(dirB)
	}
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
	unassigned.Persistence = &store.AgentPersistenceHandle{Provider: "fixture", SessionID: "unassigned"}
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
	sink = connectionSinkForClientID(t, srv, "limited")
	if srv.clientSessionID(sink) != sessionID {
		t.Fatal("session changed")
	}

	caller := agentB.ID
	if sharedCheckout {
		caller = agentA.ID
	}
	for _, create := range []map[string]any{
		{"type": "agent.create.request", "requestId": "ambiguous", "config": map[string]any{"provider": "mock", "cwd": dirB}},
		{"type": "agent.create.request", "requestId": "inherited", "callerAgentId": caller, "config": map[string]any{"provider": "mock"}},
	} {
		id := create["requestId"].(string)
		sendSessionFrame(t, ctx, reconnected, create)
		kind, result := readSessionResponseForTestRequest(t, ctx, reconnected, id)
		if kind != "rpc_error" || result["code"] != "access_denied" {
			t.Fatalf("%s creation without Workspace ID: %s %v", id, kind, result["code"])
		}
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
	allowed := readSessionResponseForRequest(t, ctx, reconnected, "agent.get.response", "allowed")
	visible, _ := allowed["agent"].(map[string]any)
	if visible["id"] != agentA.ID {
		t.Fatalf("allowed read = %v, want agent A", visible["id"])
	}
	for _, request := range []map[string]any{
		{"type": "agent.get.request", "requestId": "other", "agentId": agentB.ID},
		{"type": "agent.get.request", "requestId": "unassigned", "agentId": unassigned.ID},
		{"type": "agent.import.request", "requestId": "no-target", "providerId": "fixture", "providerHandleId": "missing"},
		{"type": "agent.resume.request", "requestId": "unknown", "handle": map[string]any{"provider": "fixture", "sessionId": "missing"}},
		{"type": "agent.resume.request", "requestId": "resume", "handle": map[string]any{"provider": "fixture", "sessionId": "unassigned"}},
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
		updated := readSessionResponseForRequest(t, ctx, manager, "agent.update.response", rec.ID)
		if updated["accepted"] != true {
			t.Fatalf("manager update for %s failed: %v", rec.ID, updated["error"])
		}
	}
	expectUpdate := func(want string) {
		t.Helper()
		event := readUntilSessionType(t, ctx, reconnected, "agent_update", "")
		agent, _ := event["agent"].(map[string]any)
		if got := agent["id"]; got != want {
			t.Fatalf("agent update = %v, want %s", got, want)
		}
	}
	expectUpdate(agentA.ID)

	// Upserts can arrive before their record is available to the store lookup.
	sendUpdate := func(id, workspaceID string) {
		t.Helper()
		agent := map[string]any{"id": id, "cwd": dirA}
		if workspaceID != "" {
			agent["workspaceId"] = workspaceID
		}
		if err := srv.sendSessionMsg(ctx, sink, "agent_update", map[string]any{"kind": "upsert", "agent": agent}); err != nil {
			t.Fatal(err)
		}
	}
	const missing = "44444444-4444-4444-8444-444444444444"
	const assigned = "55555555-5555-4555-8555-555555555555"
	sendUpdate(missing, "")
	sendUpdate(assigned, a.WorkspaceID)
	expectUpdate(assigned)

	sendSessionFrame(t, ctx, manager, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "path-only", "sessionId": sessionID,
		"scope": map[string]any{"pathPrefixes": []string{dirA}},
	})
	if readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", "path-only")["updated"] != true {
		t.Fatal("path-only scope not applied")
	}
	sendUpdate(missing, "")
	expectUpdate(missing)
}
