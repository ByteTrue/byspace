package server

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/pathutil"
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

func testScopedAgentMutations(t *testing.T, link func(*testing.T, string, string)) {
	clearAdmissionOverrides(t)
	t.Setenv("BYSPACE_NODE_ENV", "development")
	dir := t.TempDir()
	nested := filepath.Join(dir, "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside")
	link(t, outside, t.TempDir())
	srv, ctx, url := openAuthorizationTestServer(t)
	manager := dialOpenSession(t, ctx, url, "manager")
	project, ordinary, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	run, err := srv.store.CreateScheduledLocalWorkspace(dir, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	archived := func(handle, ws string) string {
		t.Helper()
		rec := store.AgentRecord{
			ID: newAgentID(), Provider: "mock", WorkspaceID: ws, Cwd: dir,
			CreatedAt: now, UpdatedAt: now, ArchivedAt: &now, LastStatus: "closed",
			Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: handle, NativeHandle: handle},
		}
		if err := srv.store.UpsertAgent(rec); err != nil {
			t.Fatal(err)
		}
		return rec.ID
	}
	explicit, implicit := archived("explicit", run.WorkspaceID), archived("implicit", run.WorkspaceID)
	archived("duplicate", run.WorkspaceID)
	archived("duplicate", run.WorkspaceID)
	archived("ordinary", ordinary.WorkspaceID)
	archived("missing", "")
	relativeID := archived("relative", run.WorkspaceID)
	if _, _, err := srv.store.UpdateAgent(relativeID, func(rec *store.AgentRecord) bool { rec.Cwd = "~/nested"; return true }); err != nil {
		t.Fatal(err)
	}
	readOnlyID := archived("readonly", run.WorkspaceID)
	_, pub, key, device := createAccessTestAccountAndDevice(t, ctx, manager, url, "limited", []string{"workspace.read", "workspace.write"})
	sink := connectionSinkForClientID(t, srv, "limited")
	sessionID := srv.clientSessionID(sink)
	type message = map[string]any
	sendSessionFrame(t, ctx, manager, message{"type": "access.session.set_scope.request", "requestId": "set", "sessionId": sessionID,
		"scope": message{"projectIds": []string{project.ProjectID}, "workspaceIds": []string{run.WorkspaceID}, "pathPrefixes": []string{dir}}})
	if readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", "set")["updated"] != true {
		t.Fatal("scope not applied")
	}
	wantWorkspace, wantCwd := run.WorkspaceID, nested
	check := func(op, name string, fields message, wantID string) {
		t.Helper()
		before, err := srv.store.ListAgents()
		if err != nil {
			t.Fatal(err)
		}
		workspaces, err := srv.store.ListWorkspaces()
		if err != nil {
			t.Fatal(err)
		}
		fields["type"], fields["requestId"] = "agent."+op+".request", name
		sendSessionFrame(t, ctx, device, fields)
		kind, result := readSessionResponseForTestRequest(t, ctx, device, name)
		after, err := srv.store.ListAgents()
		if err != nil {
			t.Fatal(err)
		}
		current, err := srv.store.ListWorkspaces()
		if err != nil || !reflect.DeepEqual(workspaces, current) {
			t.Errorf("%s changed Workspaces: %v", name, err)
		}
		if wantID == "" {
			denied := kind == "rpc_error" && result["code"] == "access_denied"
			if !denied || !reflect.DeepEqual(before, after) {
				t.Errorf("%s: expected denial without Agent writes, got %s", name, kind)
			}
			return
		}
		snap, _ := result["agent"].(message)
		id, _ := snap["id"].(string)
		rec, err := srv.store.GetAgent(id)
		if err != nil || rec == nil {
			t.Fatalf("%s: missing saved Agent: %v", name, err)
		}
		correctOwner := rec.WorkspaceID == wantWorkspace && snap["workspaceId"] == wantWorkspace
		if kind != "agent."+op+".response" {
			t.Errorf("%s: unexpected response %s", name, kind)
		}
		activeOwner := correctOwner && rec.ArchivedAt == nil
		if !activeOwner {
			t.Errorf("%s: expected active Agent in %s", name, wantWorkspace)
		}
		if wantID == "new" {
			existed := slices.ContainsFunc(before, func(a store.AgentRecord) bool { return a.ID == id })
			if existed || len(after) != len(before)+1 {
				t.Errorf("%s: expected one new Agent", name)
			}
			if !filepath.IsAbs(rec.Cwd) || !pathutil.AreEquivalent(rec.Cwd, wantCwd) {
				t.Errorf("%s: unexpected directory, got %q", name, rec.Cwd)
			}
		} else if id != wantID || len(after) != len(before) {
			t.Errorf("%s: expected original Agent", name)
		}
	}
	resume := func(handle string) message {
		return message{"handle": message{"provider": "mock", "sessionId": handle}}
	}
	check("import", "cwd", message{"providerId": "mock", "providerHandleId": "cwd", "cwd": dir}, "")
	check("resume", "duplicate", resume("duplicate"), "")
	check("resume", "missing", resume("missing"), "")
	req := resume("explicit")
	req["workspaceId"] = run.WorkspaceID
	check("resume", "explicit", req, explicit)
	if err := device.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, sink)
	device = startDeviceProofHandshake(t, ctx, url, "limited", pub, key, nil)
	readUntilSessionType(t, ctx, device, "status", "server_info")
	if srv.clientSessionID(connectionSinkForClientID(t, srv, "limited")) != sessionID {
		t.Fatal("session changed")
	}
	for _, path := range []string{outside, filepath.Join(outside, "future")} {
		check("create", "outside-"+filepath.Base(path), message{"workspaceId": run.WorkspaceID, "config": message{"provider": "mock", "cwd": path}}, "")
	}
	check("import", "other", message{"providerId": "mock", "providerHandleId": "ordinary", "workspaceId": run.WorkspaceID, "cwd": dir}, "")
	check("resume", "implicit", resume("implicit"), implicit)
	t.Setenv("HOME", dir)
	check("resume", "relative", resume("relative"), "")
	check("create", "create", message{"workspaceId": run.WorkspaceID, "config": message{"provider": "mock", "cwd": "~/nested"}}, "new")
	// Seed the completed request without submitting a prompt.
	srv.rememberIdempotentAgent("nested", implicit)
	check("create", "retry", message{"workspaceId": run.WorkspaceID, "idempotencyKey": "nested", "config": message{"provider": "mock", "cwd": nested}}, "")
	check("import", "import", message{"providerId": "mock", "providerHandleId": "fresh", "workspaceId": run.WorkspaceID, "cwd": "~/nested"}, "new")
	check("create", "child", message{"workspaceId": run.WorkspaceID, "callerAgentId": implicit, "config": message{"provider": "mock", "cwd": "nested"}}, "new")
	alias := filepath.Join(t.TempDir(), "alias")
	link(t, alias, nested)
	archived(filepath.Join(nested, "existing.jsonl"), ordinary.WorkspaceID)
	if err := os.WriteFile(filepath.Join(nested, "existing.jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check("import", "file-alias", message{"providerId": "mock", "providerHandleId": filepath.Join(alias, "existing.jsonl"), "workspaceId": run.WorkspaceID, "cwd": nested}, "")
	sendSessionFrame(t, ctx, manager, message{"type": "access.session.set_scope.request", "requestId": "both", "sessionId": sessionID,
		"scope": message{"projectIds": []string{project.ProjectID}, "workspaceIds": []string{run.WorkspaceID, ordinary.WorkspaceID}, "pathPrefixes": []string{dir}}})
	if readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", "both")["updated"] != true {
		t.Fatal("shared grant was not applied")
	}
	mismatch := resume("ordinary")
	mismatch["workspaceId"] = run.WorkspaceID
	check("resume", "mismatch", mismatch, "")
	wantWorkspace, wantCwd = ordinary.WorkspaceID, dir
	check("create", "ordinary-create", message{"config": message{"provider": "mock", "cwd": dir}}, "new")
	check("import", "ordinary-import", message{"providerId": "mock", "providerHandleId": "ordinary-fresh", "cwd": dir}, "new")
	broken := filepath.Join(srv.homeDir, "agents", newAgentID()+".json")
	if err := os.WriteFile(broken, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	check("import", "unreadable", message{"providerId": "mock", "providerHandleId": "unreadable", "workspaceId": run.WorkspaceID, "cwd": nested}, "")

	reader := inviteRestrictedClient(t, ctx, manager, url, "reader", []string{"workspace.read"})
	request := resume("readonly")
	request["type"], request["requestId"] = "agent.resume.request", "readonly"
	sendSessionFrame(t, ctx, reader, request)
	kind, result := readSessionResponseForTestRequest(t, ctx, reader, "readonly")
	saved, err := srv.store.GetAgent(readOnlyID)
	permissionDenied := kind == "status" && result["error"] == "Permission denied for agent.resume.request"
	stillArchived := err == nil && saved != nil && saved.ArchivedAt != nil
	if !permissionDenied || !stillArchived {
		t.Errorf("read-only resume: %s %v", kind, err)
	}

	// Omission leaves a dimension unrestricted. An explicit empty list denies all.
	for _, dimension := range []string{"projectIds", "workspaceIds", "pathPrefixes"} {
		sendSessionFrame(t, ctx, manager, message{
			"type": "access.session.set_scope.request", "requestId": dimension, "sessionId": sessionID,
			"scope": message{dimension: []string{}},
		})
		if readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", dimension)["updated"] != true {
			t.Fatalf("empty %s was not applied", dimension)
		}
		check("create", "empty-"+dimension, message{"workspaceId": run.WorkspaceID, "config": message{"provider": "mock", "cwd": nested}}, "")
	}
	sink = connectionSinkForClientID(t, srv, "limited")
	if err := device.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, sink)
	device = startDeviceProofHandshake(t, ctx, url, "limited", pub, key, nil)
	readUntilSessionType(t, ctx, device, "status", "server_info")
	check("create", "empty-reconnected", message{"workspaceId": run.WorkspaceID, "config": message{"provider": "mock", "cwd": nested}}, "")
}
