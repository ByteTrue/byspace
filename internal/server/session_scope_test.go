package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

type sessionScopeFixture struct {
	srv        *Server
	ctx        context.Context
	wsURL      string
	ownerWS    *websocket.Conn
	scopedWS   *websocket.Conn
	rootDir    string
	dirA       string
	dirB       string
	projectA   store.ProjectRecord
	projectB   store.ProjectRecord
	workspaceA store.WorkspaceRecord
	workspaceB store.WorkspaceRecord
	agentA     store.AgentRecord
	agentB     store.AgentRecord
	terminalA  string
	terminalB  string
}

func newSessionScopeFixture(t *testing.T) *sessionScopeFixture {
	t.Helper()
	rootDir := t.TempDir()
	dirA := filepath.Join(rootDir, "a")
	dirB := filepath.Join(rootDir, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	projectA, workspaceA, err := srv.store.EnsureWorkspaceForCwd(dirA)
	if err != nil {
		t.Fatal(err)
	}
	projectB, workspaceB, err := srv.store.EnsureWorkspaceForCwd(dirB)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agentA := store.AgentRecord{
		ID: "11111111-1111-4111-8111-111111111111", Provider: "pi", Cwd: dirA,
		WorkspaceID: workspaceA.WorkspaceID, Title: stringPtrForScope("Agent A"),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	agentB := store.AgentRecord{
		ID: "22222222-2222-4222-8222-222222222222", Provider: "pi", Cwd: dirB,
		WorkspaceID: workspaceB.WorkspaceID, Title: stringPtrForScope("Agent B"),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(agentA); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(agentB); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ownerWS := dialOpenSession(t, ctx, wsURL, "scope-owner")
	f := &sessionScopeFixture{
		srv: srv, ctx: ctx, wsURL: wsURL, ownerWS: ownerWS,
		rootDir: rootDir, dirA: dirA, dirB: dirB,
		projectA: projectA, projectB: projectB,
		workspaceA: workspaceA, workspaceB: workspaceB,
		agentA: agentA, agentB: agentB,
	}
	f.terminalA = f.createTerminal(t, dirA, workspaceA.WorkspaceID)
	f.terminalB = f.createTerminal(t, dirB, workspaceB.WorkspaceID)
	f.scopedWS = dialOpenSession(t, ctx, wsURL, "scope-limited")
	scopedSessionID := f.sessionIDForOtherConnection(t)
	sendSessionFrame(t, ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_set",
		"sessionId": scopedSessionID,
		"scope": map[string]any{
			"projectIds":   []string{projectA.ProjectID},
			"workspaceIds": []string{workspaceA.WorkspaceID},
			"pathPrefixes": []string{dirA},
		},
	})
	scopePayload := readUntilSessionType(t, ctx, f.ownerWS, "access.session.set_scope.response", "")
	if scopePayload["updated"] != true {
		t.Fatalf("scope set = %+v", scopePayload)
	}
	sendSessionFrame(t, ctx, f.scopedWS, map[string]any{
		"type": "agent.list.request", "requestId": "scope_subscribe_agents",
		"scope": "active", "subscribe": map[string]any{},
	})
	_ = readUntilSessionType(t, ctx, f.scopedWS, "agent.list.response", "")
	sendSessionFrame(t, ctx, f.scopedWS, map[string]any{
		"type": "workspace.list.request", "requestId": "scope_subscribe_workspaces",
		"subscribe": map[string]any{},
	})
	_ = readUntilSessionType(t, ctx, f.scopedWS, "workspace.list.response", "")
	sendSessionFrame(t, ctx, f.scopedWS, map[string]any{
		"type": "terminal.list.subscribe.request", "requestId": "scope_terminals",
		"cwd": dirA, "workspaceId": workspaceA.WorkspaceID,
	})
	_ = readUntilSessionType(t, ctx, f.scopedWS, "terminal.list.subscribe.response", "")
	return f
}

func stringPtrForScope(value string) *string { return &value }

func (f *sessionScopeFixture) createTerminal(t *testing.T, cwd, workspaceID string) string {
	t.Helper()
	f.ownerWS.SetReadLimit(16 << 20)
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "terminal.create.request", "requestId": "term_" + filepath.Base(cwd),
		"cwd": cwd, "workspaceId": workspaceID,
	})
	payload := readUntilSessionType(t, f.ctx, f.ownerWS, "terminal.create.response", "")
	term, _ := payload["terminal"].(map[string]any)
	id, _ := term["id"].(string)
	if id == "" {
		t.Fatalf("terminal create payload = %+v", payload)
	}
	return id
}

func (f *sessionScopeFixture) sessionIDForOtherConnection(t *testing.T) string {
	t.Helper()
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "daemon.clients.list.request", "requestId": "clients_scope",
	})
	payload := readUntilSessionType(t, f.ctx, f.ownerWS, "daemon.clients.list.response", "")
	for _, raw := range payload["sessions"].([]any) {
		session := raw.(map[string]any)
		if session["isCurrentSession"] == false {
			if id, _ := session["sessionId"].(string); id != "" {
				return id
			}
		}
	}
	t.Fatalf("scoped session not found in %+v", payload)
	return ""
}

func (f *sessionScopeFixture) createSchedule(t *testing.T, target map[string]any) string {
	t.Helper()
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "schedule.create.request", "requestId": "schedule_create",
		"name": "scope schedule", "prompt": "check scope", "runOnCreate": false,
		"cadence": map[string]any{"type": "every", "everyMs": 3600000},
		"target":  target,
	})
	payload := readUntilSessionType(t, f.ctx, f.ownerWS, "schedule.create.response", "")
	sched, _ := payload["schedule"].(map[string]any)
	id, _ := sched["id"].(string)
	if id == "" {
		t.Fatalf("schedule create payload = %+v", payload)
	}
	return id
}

func readSessionResponseForRequest(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType, requestID string) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("reading %s for %s: %v", wantType, requestID, err)
		}
		payload, ok := matchSessionFrame(data, wantType, "")
		if !ok {
			continue
		}
		if requestID == "" || payload["requestId"] == requestID {
			return payload
		}
	}
}

func expectScopedAccessDenied(t *testing.T, f *sessionScopeFixture, request map[string]any) {
	t.Helper()
	requestID, _ := request["requestId"].(string)
	if requestID == "" {
		t.Fatalf("request missing requestId: %+v", request)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, request)
	payload := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "rpc_error", requestID)
	if payload["code"] != "access_denied" {
		t.Fatalf("%v = %+v, want access_denied", request["type"], payload)
	}
}

func TestSessionScopeInboundDeniesOutOfScopeResources(t *testing.T) {
	f := newSessionScopeFixture(t)

	// A file that exists inside the allowed workspace but outside the scoped path is denied.
	if err := os.WriteFile(filepath.Join(f.dirB, "outside.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dirA, "inside.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	scheduleTargetAgentB := f.createSchedule(t, map[string]any{
		"type": "agent", "agentId": f.agentB.ID,
	})
	scheduleTargetNewB := f.createSchedule(t, map[string]any{
		"type": "new-agent",
		"config": map[string]any{
			"provider": "pi", "cwd": f.dirB,
		},
	})
	scheduleTargetNewA := f.createSchedule(t, map[string]any{
		"type": "new-agent",
		"config": map[string]any{
			"provider": "pi", "cwd": f.dirA,
		},
	})

	requests := []map[string]any{
		// Project and workspace targets.
		{"type": "project.rename.request", "requestId": "deny_1", "projectId": f.projectB.ProjectID, "customName": "Nope"},
		{"type": "project.icon.get.request", "requestId": "deny_2", "projectId": f.projectB.ProjectID},
		{"type": "project.remove.request", "requestId": "deny_3", "projectId": f.projectB.ProjectID},
		{"type": "project.add.request", "requestId": "deny_4", "cwd": f.dirB},
		{"type": "project.open.request", "requestId": "deny_5", "cwd": f.dirB},
		{"type": "workspace.create.request", "requestId": "deny_6", "source": map[string]any{"kind": "directory", "path": f.dirB}},
		{"type": "workspace.pin.set.request", "requestId": "deny_7", "workspaceId": f.workspaceB.WorkspaceID, "pinned": true},
		{"type": "workspace.clear_attention.request", "requestId": "deny_8", "workspaceId": []string{f.workspaceA.WorkspaceID, f.workspaceB.WorkspaceID}},
		{"type": "workspace.mark_unread.request", "requestId": "deny_9", "workspaceId": f.workspaceB.WorkspaceID},
		{"type": "workspace.archive.request", "requestId": "deny_10", "workspaceId": f.workspaceB.WorkspaceID},
		{"type": "workspace.recovery.restore.request", "requestId": "deny_11", "workspaceId": f.workspaceB.WorkspaceID},
		{"type": "workspace.label.assignment.set.request", "requestId": "deny_12", "workspaceId": f.workspaceB.WorkspaceID, "label": map[string]any{"name": "x", "color": "gray"}, "assigned": true},
		{"type": "workspace.label.update.request", "requestId": "deny_13", "name": "x", "newName": "y"},
		{"type": "workspace.script.list.request", "requestId": "deny_14", "workspaceId": f.workspaceB.WorkspaceID},
		{"type": "workspace.setup.get_status.request", "requestId": "deny_15", "workspaceId": f.workspaceB.WorkspaceID},
		{"type": "workspace.setup.run.request", "requestId": "deny_16", "workspaceId": f.workspaceB.WorkspaceID},

		// Agent targets.
		{"type": "agent.get.request", "requestId": "deny_17", "agentId": f.agentB.ID},
		{"type": "agent.update.request", "requestId": "deny_18", "agentId": f.agentB.ID, "name": "Nope"},
		{"type": "agent.archive.request", "requestId": "deny_19", "agentId": f.agentB.ID},
		{"type": "agent.delete.request", "requestId": "deny_20", "agentId": f.agentB.ID},
		{"type": "agent.message.send.request", "requestId": "deny_21", "agentId": f.agentB.ID, "text": "hello"},
		{"type": "agent.wait_for_finish.request", "requestId": "deny_22", "agentId": f.agentB.ID},
		{"type": "agent.timeline.get.request", "requestId": "deny_23", "agentId": f.agentB.ID, "cwd": f.dirB},
		{"type": "agent.model.set.request", "requestId": "deny_24", "agentId": f.agentB.ID, "modelId": "m"},
		{"type": "agent.cancel.request", "requestId": "deny_25", "agentId": f.agentB.ID},
		{"type": "agent.clear_attention.request", "requestId": "deny_26", "agentId": f.agentB.ID},
		{"type": "agent.close_items.request", "requestId": "deny_27", "agentIds": []string{f.agentB.ID}, "terminalIds": []string{}},
		{"type": "agent.timeline.set_subscription.request", "requestId": "deny_28", "agentIds": []string{f.agentB.ID}},
		{"type": "agent.create.request", "requestId": "deny_29", "config": map[string]any{"provider": "pi", "cwd": f.dirB}},
		{"type": "agent.create.request", "requestId": "deny_30", "workspaceId": f.workspaceB.WorkspaceID, "config": map[string]any{"provider": "pi"}},
		{"type": "agent.create.request", "requestId": "deny_31", "callerAgentId": f.agentB.ID, "config": map[string]any{"provider": "pi", "cwd": f.dirA}},
		{"type": "agent.create.request", "requestId": "deny_32", "labels": map[string]any{ParentAgentIDLabel: f.agentB.ID}, "config": map[string]any{"provider": "pi", "cwd": f.dirA}},
		{"type": "agent.import.request", "requestId": "deny_33", "workspaceId": f.workspaceB.WorkspaceID, "providerId": "pi", "providerHandleId": "h"},
		{"type": "workspace.worktree.create.request", "requestId": "deny_34", "cwd": f.dirA, "projectId": f.projectB.ProjectID},

		// Terminal targets.
		{"type": "terminal.create.request", "requestId": "deny_35", "cwd": f.dirB},
		{"type": "terminal.create.request", "requestId": "deny_36", "workspaceId": f.workspaceB.WorkspaceID, "cwd": f.dirB},
		{"type": "terminal.create.request", "requestId": "deny_37", "agentId": f.agentB.ID, "cwd": f.dirA},
		{"type": "terminal.rename.request", "requestId": "deny_38", "terminalId": f.terminalB, "title": "Nope"},
		{"type": "terminal.capture.request", "requestId": "deny_39", "terminalId": f.terminalB},
		{"type": "terminal.kill.request", "requestId": "deny_40", "terminalId": f.terminalB},
		{"type": "terminal.subscribe.request", "requestId": "deny_41", "terminalId": f.terminalB},
		{"type": "terminal.list.request", "requestId": "deny_42", "workspaceId": f.workspaceB.WorkspaceID},

		// Filesystem and project directory targets.
		{"type": "file.explorer.request", "requestId": "deny_43", "cwd": f.dirB, "path": ".", "mode": "list"},
		{"type": "fs.file.write.request", "requestId": "deny_44", "cwd": f.dirB, "path": "file.txt", "content": "x"},
		{"type": "fs.entry.delete.request", "requestId": "deny_45", "cwd": f.dirA, "path": "../b/outside.txt"},
		{"type": "fs.entry.duplicate.request", "requestId": "deny_46", "cwd": f.dirA, "path": "../b/outside.txt"},
		{"type": "project.directory.list.request", "requestId": "deny_47", "path": f.dirB},
		{"type": "project.directory.suggest.request", "requestId": "deny_48", "cwd": f.dirB, "query": "out"},
		{"type": "project.create_directory.request", "requestId": "deny_49", "parentPath": f.dirB, "name": "created"},
		{"type": "project.create_directory.request", "requestId": "deny_50", "parentPath": filepath.Join(f.dirA, "..", "b"), "name": "created"},
		{"type": "project.github.clone.request", "requestId": "deny_51", "repo": "owner/repo", "targetDirectory": f.dirB},
		{"type": "project.github.clone.request", "requestId": "deny_52", "repo": "owner/repo", "targetDirectory": filepath.Join(f.dirA, "..", "b")},
		{"type": "fs.entry.create.request", "requestId": "deny_53", "cwd": f.dirA, "parentPath": "../b", "name": "created.txt", "kind": "file"},
		{"type": "fs.entry.create.request", "requestId": "deny_54", "cwd": f.dirA, "parentPath": ".", "name": "../escape.txt", "kind": "file"},
		{"type": "fs.entry.rename.request", "requestId": "deny_55", "cwd": f.dirA, "path": "inside.txt", "name": "../escape.txt"},
		{"type": "fs.entry.rename.request", "requestId": "deny_56", "cwd": f.dirA, "path": "../b/outside.txt", "name": "renamed.txt"},
		{"type": "project.config.read.request", "requestId": "deny_57", "repoRoot": f.dirB},
		{"type": "project.config.write.request", "requestId": "deny_58", "repoRoot": f.dirB, "config": map[string]any{}},
		{"type": "checkout.get_status.request", "requestId": "deny_59", "cwd": f.dirB},
		{"type": "provider.session.list_recent.request", "requestId": "deny_60", "cwd": f.dirB},

		// Schedule targets.
		{"type": "schedule.create.request", "requestId": "deny_61", "prompt": "x", "cadence": map[string]any{"type": "every", "everyMs": 3600000}, "target": map[string]any{"type": "agent", "agentId": f.agentB.ID}},
		{"type": "schedule.create.request", "requestId": "deny_62", "prompt": "x", "cadence": map[string]any{"type": "every", "everyMs": 3600000}, "target": map[string]any{"type": "new-agent", "config": map[string]any{"provider": "pi", "cwd": f.dirB}}},
		{"type": "schedule.inspect.request", "requestId": "deny_63", "scheduleId": scheduleTargetAgentB},
		{"type": "schedule.logs.request", "requestId": "deny_64", "scheduleId": scheduleTargetAgentB},
		{"type": "schedule.pause.request", "requestId": "deny_65", "scheduleId": scheduleTargetAgentB},
		{"type": "schedule.resume.request", "requestId": "deny_66", "scheduleId": scheduleTargetNewB},
		{"type": "schedule.delete.request", "requestId": "deny_67", "scheduleId": scheduleTargetAgentB},
		{"type": "schedule.run_once.request", "requestId": "deny_68", "scheduleId": scheduleTargetAgentB},
		{"type": "schedule.update.request", "requestId": "deny_69", "expectedRevision": "stale", "scheduleId": scheduleTargetAgentB, "name": "Nope"},
		{"type": "schedule.update.request", "requestId": "deny_70", "expectedRevision": "stale", "scheduleId": scheduleTargetNewA, "newAgentConfig": map[string]any{"cwd": f.dirB}},
	}
	for _, request := range requests {
		expectScopedAccessDenied(t, f, request)
	}

	// In-scope destinations still work through the same handlers.
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.entry.create.request", "requestId": "allow_create",
		"cwd": f.dirA, "parentPath": "sub", "name": "created.txt", "kind": "file",
	})
	created := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.entry.create.response", "allow_create")
	if created["success"] != true {
		t.Fatalf("in-scope file create = %+v", created)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "fs.entry.rename.request", "requestId": "allow_rename",
		"cwd": f.dirA, "path": "inside.txt", "name": "renamed.txt",
	})
	renamed := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "fs.entry.rename.response", "allow_rename")
	if renamed["success"] != true {
		t.Fatalf("in-scope file rename = %+v", renamed)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "project.create_directory.request", "requestId": "allow_mkdir",
		"parentPath": f.dirA, "name": "newdir",
	})
	mkdir := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "project.create_directory.response", "allow_mkdir")
	if mkdir["error"] != nil {
		t.Fatalf("in-scope create directory = %+v", mkdir)
	}
	if info, err := os.Stat(filepath.Join(f.dirA, "newdir")); err != nil || !info.IsDir() {
		t.Fatalf("in-scope directory not created: %v", err)
	}
}

func TestSessionScopeOutboundFiltersEventsAndLists(t *testing.T) {
	f := newSessionScopeFixture(t)
	scheduleA := f.createSchedule(t, map[string]any{"type": "agent", "agentId": f.agentA.ID})
	scheduleB := f.createSchedule(t, map[string]any{"type": "agent", "agentId": f.agentB.ID})

	// Directory/list responses only include in-scope resources.
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "project.list.request", "requestId": "list_projects"})
	projects := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "project.list.response", "list_projects")
	projectIDs := scopeIDs(projects["projects"], "projectId")
	if len(projectIDs) != 1 || projectIDs[0] != f.projectA.ProjectID {
		t.Fatalf("scoped projects = %+v", projectIDs)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "workspace.list.request", "requestId": "list_workspaces"})
	workspaces := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "workspace.list.response", "list_workspaces")
	workspaceIDs := scopeIDs(workspaces["entries"], "id")
	if len(workspaceIDs) != 1 || workspaceIDs[0] != f.workspaceA.WorkspaceID {
		t.Fatalf("scoped workspaces = %+v", workspaceIDs)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "agent.list.request", "requestId": "list_agents"})
	agents := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "agent.list.response", "list_agents")
	agentIDs := scopeAgentIDs(agents["entries"])
	if len(agentIDs) != 1 || agentIDs[0] != f.agentA.ID {
		t.Fatalf("scoped agents = %+v", agentIDs)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "terminal.list.request", "requestId": "list_terminals"})
	terminals := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "terminal.list.response", "list_terminals")
	terminalIDs := scopeIDs(terminals["terminals"], "id")
	if len(terminalIDs) != 1 || terminalIDs[0] != f.terminalA {
		t.Fatalf("scoped terminals = %+v", terminalIDs)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "schedule.list.request", "requestId": "list_schedules"})
	schedules := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "schedule.list.response", "list_schedules")
	scheduleIDs := scopeIDs(schedules["schedules"], "id")
	if len(scheduleIDs) != 1 || scheduleIDs[0] != scheduleA {
		t.Fatalf("scoped schedules = %+v, want only %s (out %s)", scheduleIDs, scheduleA, scheduleB)
	}

	// Out-of-scope mutations broadcast before in-scope mutations; the scoped socket's next
	// matching event must be the in-scope one, proving the out-of-scope event was filtered.
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin_b",
		"workspaceId": f.workspaceB.WorkspaceID, "pinned": true,
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "workspace.pin.set.response", "pin_b")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin_a",
		"workspaceId": f.workspaceA.WorkspaceID, "pinned": true,
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "workspace.pin.set.response", "pin_a")
	workspaceEvent := readUntilSessionType(t, f.ctx, f.scopedWS, "workspace_update", "")
	workspacePayload, _ := workspaceEvent["workspace"].(map[string]any)
	if workspacePayload["id"] != f.workspaceA.WorkspaceID {
		t.Fatalf("scoped workspace event = %+v, want only workspace A", workspaceEvent)
	}

	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "project.rename.request", "requestId": "rename_b",
		"projectId": f.projectB.ProjectID, "customName": "Project B renamed",
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "project.rename.response", "rename_b")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "project.rename.request", "requestId": "rename_a",
		"projectId": f.projectA.ProjectID, "customName": "Project A renamed",
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "project.rename.response", "rename_a")
	projectEvent := readUntilSessionType(t, f.ctx, f.scopedWS, "project.update", "")
	projectPayload, _ := projectEvent["project"].(map[string]any)
	if projectPayload["projectId"] != f.projectA.ProjectID {
		t.Fatalf("scoped project event = %+v, want only project A", projectEvent)
	}

	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "agent.update.request", "requestId": "update_b",
		"agentId": f.agentB.ID, "name": "Agent B renamed",
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "agent.update.response", "update_b")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "agent.update.request", "requestId": "update_a",
		"agentId": f.agentA.ID, "name": "Agent A renamed",
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "agent.update.response", "update_a")
	agentEvent := readUntilSessionType(t, f.ctx, f.scopedWS, "agent_update", "")
	agentPayload, _ := agentEvent["agent"].(map[string]any)
	if agentPayload["id"] != f.agentA.ID {
		t.Fatalf("scoped agent event = %+v, want only agent A", agentEvent)
	}

	// A terminal broadcast in workspace B is dropped, and a cross-workspace broadcast only carries
	// in-scope terminal entries.
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename_term_b",
		"terminalId": f.terminalB, "title": "Terminal B renamed",
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "terminal.rename.response", "rename_term_b")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "terminal.create.request", "requestId": "create_term_c", "cwd": f.dirA,
	})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "terminal.create.response", "create_term_c")
	terminalEvent := readUntilSessionType(t, f.ctx, f.scopedWS, "terminals_changed", "")
	if terminalEvent["cwd"] != f.dirA {
		t.Fatalf("scoped terminal event = %+v, want cwd %s", terminalEvent, f.dirA)
	}
	ids := scopeIDs(terminalEvent["terminals"], "id")
	if len(ids) == 0 {
		t.Fatalf("scoped terminal event has no in-scope entries: %+v", terminalEvent)
	}
	for _, id := range ids {
		if id == f.terminalB {
			t.Fatalf("scoped terminal event leaked out-of-scope terminal %s: %+v", id, terminalEvent)
		}
	}

	// Unscoped sessions keep seeing the full directory.
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{"type": "agent.list.request", "requestId": "owner_agents"})
	ownerAgents := readSessionResponseForRequest(t, f.ctx, f.ownerWS, "agent.list.response", "owner_agents")
	if got := scopeAgentIDs(ownerAgents["entries"]); len(got) != 2 {
		t.Fatalf("unscoped agents = %+v", got)
	}
}

func scopeIDs(raw any, key string) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := entry[key].(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func scopeAgentIDs(raw any) []string {
	items, ok := raw.([]any)
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		agent, _ := entry["agent"].(map[string]any)
		if id, ok := agent["id"].(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func TestSessionScopeSurvivesReconnectAndClear(t *testing.T) {
	f := newSessionScopeFixture(t)
	scopedSink := connectionSinkForClientID(t, f.srv, "scope-limited")
	scopedSessionID := f.srv.clientSessionID(scopedSink)
	if scopedSessionID == "" {
		t.Fatal("scoped session has no session id")
	}
	if err := f.scopedWS.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatalf("close scoped connection: %v", err)
	}
	waitForSinkReleased(t, f.srv, scopedSink)

	reconnected := dialOpenSession(t, f.ctx, f.wsURL, "scope-limited")
	reconnectedSink := connectionSinkForClientID(t, f.srv, "scope-limited")
	if got := f.srv.clientSessionID(reconnectedSink); got != scopedSessionID {
		t.Fatalf("reconnected session id = %q, want %q", got, scopedSessionID)
	}
	sendSessionFrame(t, f.ctx, reconnected, map[string]any{
		"type": "agent.get.request", "requestId": "after_reconnect_denied", "agentId": f.agentB.ID,
	})
	denied := readSessionResponseForRequest(t, f.ctx, reconnected, "rpc_error", "after_reconnect_denied")
	if denied["code"] != "access_denied" {
		t.Fatalf("reconnected out-of-scope request = %+v, want access_denied", denied)
	}
	sendSessionFrame(t, f.ctx, reconnected, map[string]any{
		"type": "agent.get.request", "requestId": "after_reconnect_allowed", "agentId": f.agentA.ID,
	})
	allowed := readSessionResponseForRequest(t, f.ctx, reconnected, "agent.get.response", "after_reconnect_allowed")
	if allowed["requestId"] != "after_reconnect_allowed" {
		t.Fatalf("reconnected in-scope response = %+v", allowed)
	}

	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "scope_clear_reconnect",
		"sessionId": scopedSessionID, "scope": nil,
	})
	cleared := readUntilSessionType(t, f.ctx, f.ownerWS, "access.session.set_scope.response", "")
	if cleared["updated"] != true || cleared["scope"] != nil {
		t.Fatalf("clear scope response = %+v", cleared)
	}
	if err := reconnected.Close(websocket.StatusNormalClosure, "reconnect-cleared"); err != nil {
		t.Fatalf("close reconnected connection: %v", err)
	}
	waitForSinkReleased(t, f.srv, reconnectedSink)

	clearedConn := dialOpenSession(t, f.ctx, f.wsURL, "scope-limited")
	sendSessionFrame(t, f.ctx, clearedConn, map[string]any{
		"type": "agent.get.request", "requestId": "after_clear_allowed", "agentId": f.agentB.ID,
	})
	clearedResp := readSessionResponseForRequest(t, f.ctx, clearedConn, "agent.get.response", "after_clear_allowed")
	if clearedResp["requestId"] != "after_clear_allowed" {
		t.Fatalf("cleared-scope response = %+v", clearedResp)
	}
}

func TestSessionScopeOutboundFailsClosedAndAllowsKnownResponses(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	_, workspace, err := srv.store.EnsureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scopedSink := &recordingSink{}
	srv.mu.Lock()
	srv.sinkScopes[scopedSink] = &sessionAccessScope{WorkspaceIDs: []string{workspace.WorkspaceID}}
	srv.mu.Unlock()

	if _, ok := srv.scopeOutboundMessage(scopedSink, "future_resource_event", map[string]any{
		"workspaceId": workspace.WorkspaceID,
	}); ok {
		t.Fatal("unknown resource-bearing outbound event reached a scoped session")
	}
	if _, ok := srv.scopeOutboundMessage(&recordingSink{}, "future_resource_event", map[string]any{}); !ok {
		t.Fatal("unscoped sessions must receive outbound messages untouched")
	}
	for _, msgType := range []string{"workspace.list.response", "project.list.response", "rpc_error", "status"} {
		if _, ok := srv.scopeOutboundMessage(scopedSink, msgType, map[string]any{}); !ok {
			t.Fatalf("scoped session lost known response %s", msgType)
		}
	}
	inScopeTunnel := map[string]any{"exposure": map[string]any{
		"id": "service:" + workspace.WorkspaceID + ":web",
	}}
	if _, ok := srv.scopeOutboundMessage(scopedSink, "tunnel.exposure.changed", inScopeTunnel); !ok {
		t.Fatal("in-scope script tunnel event was dropped")
	}
	outOfScopeTunnel := map[string]any{"exposure": map[string]any{"id": "service:ws_other:web"}}
	if _, ok := srv.scopeOutboundMessage(scopedSink, "tunnel.exposure.changed", outOfScopeTunnel); ok {
		t.Fatal("out-of-scope script tunnel event leaked to scoped session")
	}
	labelUpdate := map[string]any{
		"kind": "upsert", "generation": "g1", "seq": 1,
		"label": map[string]any{"name": "global", "color": "sky"},
	}
	if _, ok := srv.scopeOutboundMessage(scopedSink, "workspace.label.update", labelUpdate); !ok {
		t.Fatal("global label catalog event was dropped for scoped session")
	}
}
