package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func archiveScheduledDirectory(t *testing.T, ctx context.Context, client *websocket.Conn, id string) {
	t.Helper()
	sendSessionFrame(t, ctx, client, map[string]any{
		"type": "workspace.archive.request", "requestId": "archive-run", "workspaceId": id,
	})
	ack := readSessionResponseForRequest(t, ctx, client, "workspace.archive.response", "archive-run")
	if ack["archivedAt"] == nil {
		t.Fatalf("archive %+v", ack)
	}
}

func TestScheduledDirectoryRestart(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	gitInit(t, home)
	srv := newIsolatedTestServer(t, home)
	source := directorySourceCase{managed: true}.create(t, srv)
	if err := os.WriteFile(filepath.Join(source.Cwd, "note"), []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	first := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	second := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	srv = newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	endpoint := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	subscriber := dialOpenSession(t, ctx, endpoint, "observer")
	srv.storeCheckoutGitRuntimeFromStatus(source.Cwd, workspace.GetCheckoutStatus(ctx, home, ""))
	snapshot := fetchWorkspacesWithSubscription(t, ctx, subscriber, "restart", map[string]any{}, nil, "workspace.list.response")
	for _, ws := range []store.WorkspaceRecord{source, first, second} {
		entry := findWorkspaceEntry(t, snapshot, ws.WorkspaceID)
		if entry == nil {
			t.Fatalf("missing %s after restart", ws.WorkspaceID)
		}
		unexpectedProject := entry["projectId"] != "" || entry["project"] != nil || entry["projectKind"] != "directory"
		if unexpectedProject {
			t.Fatalf("unexpected project on %s: %+v", ws.WorkspaceID, entry)
		}
		inherited := entry["workspaceKind"] != "directory" || entry["gitRuntime"] != nil || entry["diffStat"] != nil
		if inherited {
			t.Fatalf("inherited parent repository on %s: %+v", ws.WorkspaceID, entry)
		}
	}
	archiveScheduledDirectory(t, ctx, subscriber, first.WorkspaceID)
	ts.Close()
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	srv = newIsolatedTestServer(t, home)
	if workspaceByID(t, srv, first.WorkspaceID).ArchivedAt == nil {
		t.Fatal("archived run returned")
	}
	for _, ws := range []store.WorkspaceRecord{source, second} {
		if workspaceByID(t, srv, ws.WorkspaceID).ArchivedAt != nil {
			t.Fatalf("unexpected archive: %s", ws.WorkspaceID)
		}
	}
	agents, err := srv.store.ListByWorkspace(second.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 {
		t.Fatalf("surviving Agents: %+v", agents)
	}
	wrongSession := agents[0].ArchivedAt != nil || agents[0].Labels["byspace.schedule-run"] != second.ScheduledRunID
	if wrongSession {
		t.Fatalf("wrong surviving Agent %+v", agents[0])
	}
	data, err := os.ReadFile(filepath.Join(source.Cwd, "note"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "dirty" {
		t.Fatal("shared file changed")
	}
}

func TestScheduledDirectoryScopedUpdates(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	clearAdmissionOverrides(t)
	srv, ctx, url := openAuthorizationTestServer(t)
	manager := dialOpenSession(t, ctx, url, "manager")
	source := directorySourceCase{home: true, wantProject: true}.create(t, srv)
	run := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	sibling := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	_, pub, key, device := createAccessTestAccountAndDevice(t, ctx, manager, url, "limited", []string{"workspace.read"})
	sink := connectionSinkForClientID(t, srv, "limited")
	sessionID := srv.clientSessionID(sink)
	setScope := func(id string, scope map[string]any) {
		t.Helper()
		sendSessionFrame(t, ctx, manager, map[string]any{
			"type": "access.session.set_scope.request", "requestId": id, "sessionId": sessionID, "scope": scope,
		})
		result := readSessionResponseForRequest(t, ctx, manager, "access.session.set_scope.response", id)
		if result["updated"] != true {
			t.Fatalf("scope %s rejected: %+v", id, result)
		}
	}
	setScope("project", map[string]any{"projectIds": []string{source.ProjectID}})
	before := fetchWorkspacesWithSubscription(t, ctx, device, "before", nil, nil, "workspace.list.response")
	if !workspaceResponseContains(before, source.WorkspaceID) {
		t.Fatal("missing Home")
	}
	if workspaceResponseContains(before, run.WorkspaceID) {
		t.Fatal("Home Project leaked a run")
	}
	setScope("run", map[string]any{"workspaceIds": []string{run.WorkspaceID}, "pathPrefixes": []string{source.Cwd}})
	if err := device.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, sink)
	observer := startDeviceProofHandshake(t, ctx, url, "limited", pub, key, nil)
	readUntilSessionType(t, ctx, observer, "status", "server_info")
	after := fetchWorkspacesWithSubscription(t, ctx, observer, "after", map[string]any{}, nil, "workspace.list.response")
	if workspaceResponseContains(after, source.WorkspaceID) {
		t.Fatal("run grant leaked Home")
	}
	if !workspaceResponseContains(after, run.WorkspaceID) {
		t.Fatal("missing run after reconnect")
	}
	sendSessionFrame(t, ctx, manager, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin", "workspaceId": run.WorkspaceID, "pinned": true,
	})
	pin := readSessionResponseForRequest(t, ctx, manager, "workspace.pin.set.response", "pin")
	if pin["accepted"] != true {
		t.Fatalf("pin: %+v", pin)
	}
	next := func() map[string]any {
		t.Helper()
		update := readUntilSessionType(t, ctx, observer, "workspace_update", "")
		ws, _ := update["workspace"].(map[string]any)
		if ws["id"] != run.WorkspaceID {
			t.Fatalf("unexpected workspace update: %+v", update)
		}
		return ws
	}
	if next()["pinnedAt"] == nil {
		t.Fatal("run pin missing")
	}
	sendLabelRequestAwait(t, ctx, manager, map[string]any{
		"type": "workspace.label.assignment.set.request", "requestId": "assign", "workspaceId": run.WorkspaceID,
		"assigned": true, "label": map[string]any{"name": "Review", "color": "amber"},
	}, "workspace.label.assignment.set.response")
	labels, _ := next()["labels"].([]any)
	if !slices.Equal(labels, []any{"Review"}) {
		t.Fatalf("run labels %+v", labels)
	}
	archiveScheduledDirectory(t, ctx, manager, run.WorkspaceID)
	removed := readUntilSessionType(t, ctx, observer, "workspace_update", "")
	wrongTarget := removed["kind"] != "remove" || removed["id"] != run.WorkspaceID
	if wrongTarget {
		t.Fatalf("expected run tombstone: %+v", removed)
	}
	if removed["emptyProject"] != nil {
		t.Fatal("archive invented a Project")
	}
	sendSessionFrame(t, ctx, manager, map[string]any{
		"type": "workspace.archive.undo.request", "requestId": "undo-run",
		"archiveRequestId": "archive-run", "workspaceId": run.WorkspaceID,
	})
	undo := readSessionResponseForRequest(t, ctx, manager, "workspace.archive.undo.response", "undo-run")
	if undo["accepted"] != true {
		t.Fatalf("Home run undo: %+v", undo)
	}
	// Closing the archived Agent can also publish the run's removal.
	for {
		update := readUntilSessionType(t, ctx, observer, "workspace_update", "")
		if update["kind"] == "remove" && update["id"] == run.WorkspaceID {
			continue
		}
		restored, _ := update["workspace"].(map[string]any)
		if restored["id"] != run.WorkspaceID || restored["project"] != nil || restored["projectId"] != "" {
			t.Fatalf("unexpected recovery update: %+v", update)
		}
		break
	}
	visible := fetchWorkspacesWithSubscription(t, ctx, observer, "restored", nil, nil, "workspace.list.response")
	if !workspaceResponseContains(visible, run.WorkspaceID) || workspaceResponseContains(visible, sibling.WorkspaceID) || workspaceResponseContains(visible, source.WorkspaceID) {
		t.Fatal("Undo changed the run grant")
	}
}

// A schedule grant follows its target path. A run's Workspace grant does not.
func TestScheduledDirectoryScopedHistory(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	f := newSessionScopeFixture(t)
	id := f.createSchedule(t, map[string]any{
		"type": "new-agent", "config": map[string]any{"provider": "mock", "model": "e2e-fast-stream", "cwd": f.dirA, "archiveOnFinish": false, "isolation": "local"},
	})
	request := func(operation string, fields map[string]any) map[string]any {
		t.Helper()
		method := "schedule." + operation
		fields["type"] = method + ".request"
		fields["scheduleId"] = id
		fields["requestId"] = operation
		sendSessionFrame(t, f.ctx, f.scopedWS, fields)
		return readSessionResponseForRequest(t, f.ctx, f.scopedWS, method+".response", operation)
	}
	expectHidden := func(response map[string]any) {
		t.Helper()
		runs, ok := response["runs"].([]any)
		if !ok {
			t.Fatalf("missing runs: %+v", response)
		}
		if len(runs) != 0 {
			t.Errorf("ordinary Workspace grant returned %d sibling runs", len(runs))
		}
	}
	for _, action := range []struct {
		operation string
		fields    map[string]any
	}{
		{"run_once", map[string]any{}},
		{"inspect", map[string]any{}},
		{"update", map[string]any{"name": "Updated"}},
	} {
		schedule, _ := request(action.operation, action.fields)["schedule"].(map[string]any)
		expectHidden(schedule)
	}
	expectHidden(request("logs", map[string]any{}))
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{"type": "schedule.logs.request", "requestId": "owner", "scheduleId": id})
	owner := readSessionResponseForRequest(t, f.ctx, f.ownerWS, "schedule.logs.response", "owner")
	runs, _ := owner["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("owner runs %+v", runs)
	}
	run, _ := runs[0].(map[string]any)
	if run["status"] != "succeeded" {
		t.Fatalf("run failed: %+v", run)
	}

	sessionID := f.sessionIDForOtherConnection(t)
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "grant-run", "sessionId": sessionID,
		"scope": map[string]any{"workspaceIds": []any{run["workspaceId"]}, "pathPrefixes": []string{f.dirA}},
	})
	grant := readSessionResponseForRequest(t, f.ctx, f.ownerWS, "access.session.set_scope.response", "grant-run")
	if grant["updated"] != true {
		t.Fatalf("grant rejected: %+v", grant)
	}
	visible, _ := request("logs", map[string]any{})["runs"].([]any)
	if !reflect.DeepEqual(visible, runs) {
		t.Fatal("explicit run grant lost its history")
	}
}

func TestScheduledDirectoryLiveDiff(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())
	source := directorySourceCase{managed: true}.create(t, srv)
	gitInit(t, source.Cwd)
	branch, err := workspace.Git(t.Context(), source.Cwd, "branch", "--show-current")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.Git(t.Context(), source.Cwd, "update-ref", "refs/remotes/origin/"+strings.TrimSpace(branch), "HEAD"); err != nil {
		t.Fatal(err)
	}
	first := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	second := runDirectorySchedule(t, srv, directoryRun{cwd: source.Cwd})
	srv.reconcileAllWorkspacePlacements(t.Context())
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	subscriber := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "diff")
	fetchWorkspacesWithSubscription(t, ctx, subscriber, "diff", map[string]any{}, nil, "workspace.list.response")
	if err := os.WriteFile(filepath.Join(source.Cwd, "f.txt"), []byte("shared edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.refreshCheckoutDiffStat(ctx, source.Cwd)
	waiting := map[string]bool{source.WorkspaceID: true, first.WorkspaceID: true, second.WorkspaceID: true}
	for len(waiting) != 0 {
		msg := readUntilSessionType(t, ctx, subscriber, "workspace_update", "")
		ws, _ := msg["workspace"].(map[string]any)
		diff, _ := ws["diffStat"].(map[string]any)
		if diff["additions"] == float64(1) && ws["projectId"] == "" {
			delete(waiting, ws["id"].(string))
		}
	}
}
