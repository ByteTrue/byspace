package server

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func seedKeptLocalRuns(t *testing.T, home, dir string) (store.ProjectRecord, store.WorkspaceRecord) {
	t.Helper()
	gitInit(t, dir)
	db := store.New(home)
	project, ordinary, err := db.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archiveOnFinish := false
	sched := store.StoredSchedule{
		ID: "synthetic", Status: "paused", Prompt: "Review the change",
		Target: store.Target{Type: "new-agent", Config: &store.TargetConfig{
			Cwd: dir, Provider: "mock", Isolation: "local", ArchiveOnFinish: &archiveOnFinish,
		}},
	}
	ids := map[string]bool{ordinary.WorkspaceID: true}
	for _, run := range []string{"run-a", "run-b"} {
		ws, err := db.CreateScheduledLocalWorkspace(dir, run)
		if err != nil {
			t.Fatal(err)
		}
		if ids[ws.WorkspaceID] || ws.WorkspaceID == "" {
			t.Fatalf("reused workspace %q", ws.WorkspaceID)
		}
		ids[ws.WorkspaceID] = true
		sched.Runs = append(sched.Runs, store.Run{ID: run, WorkspaceID: &ws.WorkspaceID, StartedAt: ws.CreatedAt, Status: "running"})
		if err := db.SaveSchedule(sched); err != nil {
			t.Fatal(err)
		}
		// The fake launch reads the binding back from disk before saving an Agent.
		restarted := store.New(home)
		log, err := restarted.GetSchedule(sched.ID)
		if err != nil {
			t.Fatal(err)
		}
		if log == nil || len(log.Runs) != len(sched.Runs) {
			t.Fatalf("run log: %v", log)
		}
		pending := log.Runs[len(log.Runs)-1]
		bound := pending.ID == run && pending.WorkspaceID != nil
		if !bound || pending.AgentID != nil {
			t.Fatalf("before launch: %+v", pending)
		}
		records, err := restarted.ListWorkspaces()
		if err != nil {
			t.Fatal(err)
		}
		index := slices.IndexFunc(records, func(record store.WorkspaceRecord) bool { return record.WorkspaceID == *pending.WorkspaceID })
		if index < 0 {
			t.Fatalf("missing workspace for %s", run)
		}
		saved := records[index]
		agentID := "agent-" + run
		wrongCheckout := saved.Cwd != dir || saved.ProjectID != project.ProjectID
		ownsFiles := saved.IsBySpaceOwnedWorktree || saved.IsBySpaceOwnedDirectory
		if saved.ScheduledRunID != run || wrongCheckout || ownsFiles {
			t.Fatalf("invalid placement %+v", saved)
		}
		if err := restarted.UpsertAgent(store.AgentRecord{
			ID: agentID, WorkspaceID: saved.WorkspaceID, Cwd: dir,
			Title: &log.Prompt, Provider: "mock", CreatedAt: saved.CreatedAt,
			UpdatedAt: saved.CreatedAt, LastStatus: "idle",
		}); err != nil {
			t.Fatal(err)
		}
		pending.AgentID = &agentID
		pending.Status = "succeeded"
		pending.EndedAt = &ws.CreatedAt
		sched.Runs[len(sched.Runs)-1] = pending
		if err := db.SaveSchedule(sched); err != nil {
			t.Fatal(err)
		}
	}
	return project, ordinary
}

func TestKeptLocalRunWorkspaces(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	project, ordinary := seedKeptLocalRuns(t, home, dir)
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("shared edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, home)
	records, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	records = slices.DeleteFunc(records, func(ws store.WorkspaceRecord) bool { return ws.ProjectID != project.ProjectID })
	if len(records) != 3 {
		t.Fatalf("records %v", records)
	}
	srv.storeCheckoutGitRuntimeFromStatus(dir, workspace.GetCheckoutStatus(t.Context(), dir, ""))
	for _, ws := range records {
		diff, err := workspace.Git(t.Context(), ws.Cwd, "diff")
		if err != nil || !strings.Contains(diff, "+shared edit") {
			t.Fatalf("diff %q: %v", diff, err)
		}
		if ws.WorkspaceID == ordinary.WorkspaceID {
			continue
		}
		want := ws.ScheduledRunID + " · " + *ordinary.Branch
		for _, desc := range []map[string]any{buildWorkspaceDescriptor(ws, project), srv.workspaceDescriptor(ws, project)} {
			placement := desc["project"].(map[string]any)
			if desc["name"] != want || placement["workspaceName"] != want {
				t.Errorf("row %v placement %v, want %s", desc["name"], placement["workspaceName"], want)
			}
		}
		if _, err := srv.store.PlanWorkspaceArchive([]store.WorkspaceRecord{ws, ordinary}, nil); err == nil {
			t.Error("mixed batch eligible for checkout teardown")
		}
		agents, err := srv.store.ListByWorkspace(ws.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(agents) != 1 || agents[0].ID != "agent-"+ws.ScheduledRunID {
			t.Fatalf("agents %v", agents)
		}
	}
	trees, err := workspace.Git(t.Context(), dir, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(trees, "worktree ") != 1 {
		t.Fatalf("checkouts %q: %v", trees, err)
	}
	var conflict *store.WorkspaceConflictError
	if _, _, err := srv.store.CreateWorkspaceForDirectory(dir, ""); !errors.As(err, &conflict) || conflict.ExistingWorkspaceID != ordinary.WorkspaceID {
		t.Fatalf("duplicate: %v", err)
	}

	archived, err := srv.store.ArchiveWorkspace(ordinary.WorkspaceID, "2026-12-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.store.RestoreWorkspace(*archived); !errors.As(err, &conflict) {
		t.Errorf("restore with active run: %v", err)
	}
	if _, _, err := srv.store.EnsureWorkspaceForCwd(dir); !errors.As(err, &conflict) {
		t.Errorf("cwd adopted a run: %v", err)
	}
	if _, _, err := srv.createWorkspaceForDirectory(dir, ""); !errors.As(err, &conflict) {
		t.Errorf("ordinary creation adopted a run: %v", err)
	}
}

func TestKeptLocalRunWorkspacesArchiveUndo(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, dir := t.TempDir(), t.TempDir()
	_, main := seedKeptLocalRuns(t, home, dir)
	srv := newIsolatedTestServer(t, home)
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	log, err := srv.store.GetSchedule("synthetic")
	if err != nil {
		t.Fatal(err)
	}
	a, b := *log.Runs[0].WorkspaceID, *log.Runs[1].WorkspaceID
	check := func(id string, archived bool) {
		t.Helper()
		ws := workspaceByID(t, srv, id)
		agents, err := store.New(home).ListByWorkspace(id)
		if err != nil || (ws.ArchivedAt != nil) != archived || len(agents) != 1 || (agents[0].ArchivedAt != nil) != archived || agents[0].ID != "agent-"+ws.ScheduledRunID {
			t.Fatalf("workspace %+v agents %+v: %v", ws, agents, err)
		}
	}
	archive := func(id, request string) {
		t.Helper()
		result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{id}, false, "2026-12-01T00:00:00Z", request)()
		if result.err != nil || result.shutdownErr != nil || result.left != nil || result.removedDirectory {
			t.Fatalf("archive %+v", result)
		}
		check(id, true)
	}
	undo := func(request string) error {
		return srv.reserveWorkspaceOperation(t.Context(), undoOperation, []string{a}, false, "", request)().err
	}
	stale := workspaceByID(t, srv, a)
	archive(a, "first")
	if err := srv.store.UpsertWorkspace(stale); err == nil {
		t.Fatal("stale placement refresh revived archived run")
	}
	check(a, true)
	check(b, false)
	if err := undo("first"); err != nil {
		t.Fatal(err)
	}
	check(a, false)
	check(b, false)
	archive(a, "second")
	if !errors.Is(undo("first"), errStaleArchiveUndo) {
		t.Fatal("accepted stale undo")
	}
	check(a, true)
	archive(b, "third")
	if data, err := os.ReadFile(filepath.Join(dir, "f.txt")); err != nil || string(data) != "keep" || workspaceByID(t, srv, main.WorkspaceID).ArchivedAt != nil {
		t.Fatalf("main checkout changed %q %v", data, err)
	}
	trees, err := workspace.Git(t.Context(), dir, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(trees, "worktree ") != 1 {
		t.Fatalf("checkouts %q: %v", trees, err)
	}
}

func TestScheduledWorkspaceUndoWithArchivedOwner(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, dir := t.TempDir(), t.TempDir()
	_, main := seedKeptLocalRuns(t, home, dir)
	srv := newIsolatedTestServer(t, home)
	a, err := srv.store.GetAgent("agent-run-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{main.WorkspaceID, a.WorkspaceID} {
		result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{id}, false, "2026-12-01T00:00:00Z", "archive-"+id)()
		if result.err != nil {
			t.Fatal(result.err)
		}
	}
	undo := srv.reserveWorkspaceOperation(t.Context(), undoOperation, []string{a.WorkspaceID}, false, "", "archive-"+a.WorkspaceID)()
	if undo.err != nil {
		t.Fatal(undo.err)
	}
	if workspaceByID(t, srv, main.WorkspaceID).ArchivedAt == nil || workspaceByID(t, srv, a.WorkspaceID).ArchivedAt != nil {
		t.Fatal("wrong workspace restored")
	}
}

func TestScheduledWorkspaceCannotDisposeCheckout(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	dir := createTestWorktree(t, srv)
	_, main, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.adoptWorktreePlacement(t.Context(), &main); err != nil || !main.IsBySpaceOwnedWorktree {
		t.Fatalf("managed checkout: %v", err)
	}
	dirty := filepath.Join(dir, "dirty")
	if err := os.WriteFile(dirty, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run-a", "run-b"} {
		run, err := srv.store.CreateScheduledLocalWorkspace(dir, id)
		if err != nil {
			t.Fatal(err)
		}
		if run.IsBySpaceOwnedWorktree {
			t.Fatal("inherited worktree ownership")
		}
		if err := srv.adoptWorktreePlacement(t.Context(), &run); err != nil || run.IsBySpaceOwnedWorktree {
			t.Fatalf("adopted shared checkout: %+v %v", run, err)
		}
		result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{run.WorkspaceID}, true, "2026-12-01T00:00:00Z", "")()
		if result.err == nil || workspaceByID(t, srv, run.WorkspaceID).ArchivedAt != nil {
			t.Fatal("forced archive accepted")
		}
		if data, err := os.ReadFile(dirty); err != nil || string(data) != "keep" {
			t.Fatalf("shared files changed: %q %v", data, err)
		}
	}
}

func testScheduledWorkspaceAlias(t *testing.T, link func(*testing.T, string, string)) {
	home, dir := t.TempDir(), t.TempDir()
	gitInit(t, dir)
	alias := filepath.Join(t.TempDir(), "alias")
	link(t, alias, dir)
	srv := newIsolatedTestServer(t, home)
	_, main, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	run, err := srv.store.CreateScheduledLocalWorkspace(alias, "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.CreateScheduledLocalWorkspace(dir, "run-a"); err == nil {
		t.Fatal("bound one run twice")
	}
	if _, err := workspace.Git(t.Context(), dir, "switch", "-c", "next"); err != nil {
		t.Fatal(err)
	}
	srv.reconcileAllWorkspacePlacements(t.Context())
	for _, id := range []string{main.WorkspaceID, run.WorkspaceID} {
		ws := workspaceByID(t, srv, id)
		if ws.Cwd != dir || ws.Branch == nil || *ws.Branch != "next" {
			t.Errorf("stale placement %+v", ws)
		}
	}
	if got := srv.store.ResolveWorkspaceIDForPath(alias); got != main.WorkspaceID {
		t.Fatalf("ordinary lookup: %s", got)
	}
	promoted := run
	promoted.IsBySpaceOwnedWorktree = true
	if err := srv.store.UpsertWorkspace(promoted); err == nil {
		t.Error("acquired checkout ownership")
	}
	if _, err := srv.store.UpdateWorkspace(run.WorkspaceID, func(ws *store.WorkspaceRecord) error { ws.ScheduledRunID = ""; return nil }); err == nil {
		t.Error("lost binding")
	}
	if _, err := srv.archiveWorkspaces(t.Context(), []string{run.WorkspaceID}, "2026-12-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if got := srv.store.ResolveWorkspaceIDForPath(alias); got != main.WorkspaceID {
		t.Fatalf("alias after archive: %s", got)
	}
}

func TestScheduledRunArchiveDoesNotChangeSiblingOrHistoricalAgents(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home, dir := t.TempDir(), t.TempDir()
	seedKeptLocalRuns(t, home, dir)
	srv := newIsolatedTestServer(t, home)
	a, err := srv.store.GetAgent("agent-run-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := srv.store.GetAgent("agent-run-b")
	if err != nil {
		t.Fatal(err)
	}
	b.Labels = map[string]string{store.ParentAgentIDLabel: a.ID}
	if err := srv.store.UpsertAgent(*b); err != nil {
		t.Fatal(err)
	}
	stamp := "2026-12-01T00:00:00Z"
	old := store.AgentRecord{ID: "history", Provider: "mock", WorkspaceID: a.WorkspaceID, Cwd: dir, ArchivedAt: &stamp, LastStatus: "idle"}
	if err := srv.store.UpsertAgent(old); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []workspaceOperationKind{archiveOperation, undoOperation} {
		result := srv.reserveWorkspaceOperation(t.Context(), kind, []string{a.WorkspaceID}, false, stamp, "request")()
		if result.err != nil {
			t.Fatal(result.err)
		}
		sibling, err := srv.store.GetAgent(b.ID)
		if err != nil || sibling.Labels[store.ParentAgentIDLabel] != a.ID || sibling.ArchivedAt != nil {
			t.Errorf("sibling changed after %s: %+v %v", kind, sibling, err)
		}
		history, err := srv.store.GetAgent(old.ID)
		if err != nil || history.ArchivedAt == nil {
			t.Errorf("historical session revived after %s: %v", kind, err)
		}
	}
}

func TestScheduledWorkspaceLastReferenceKeepsManagedCheckout(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	dir := createTestWorktree(t, srv)
	_, owner, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.adoptWorktreePlacement(t.Context(), &owner); err != nil {
		t.Fatal(err)
	}
	run, err := srv.store.CreateScheduledLocalWorkspace(dir, "last")
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := srv.store.CreateScheduledLocalWorkspace(dir, "sibling")
	if err != nil {
		t.Fatal(err)
	}
	writer := seedArchiveAgent(t, srv, store.AgentRecord{ID: "writer", WorkspaceID: run.WorkspaceID, Cwd: dir})
	peer := &retryWorkspaceCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(writer, peer); err != nil {
		t.Fatal(err)
	}
	other := seedArchiveAgent(t, srv, store.AgentRecord{ID: "other", WorkspaceID: sibling.WorkspaceID, Cwd: dir})
	live := newRecordingNativeSession()
	if _, err := srv.registerAgentSession(other, live); err != nil {
		t.Fatal(err)
	}
	ack := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, run.WorkspaceID))
	if ack["directoryLeftBehind"] == nil || peer.attempts != 1 || live.closes() != 0 {
		t.Fatalf("shutdown failure: %+v", ack)
	}
	undo := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, run.WorkspaceID))
	if undo["accepted"] != true || peer.attempts != 2 || live.closes() != 0 {
		t.Fatalf("retry: %+v", undo)
	}
	for _, id := range []string{owner.WorkspaceID, sibling.WorkspaceID, run.WorkspaceID} {
		ack := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, id))
		if ack["archivedAt"] == nil || ack["directoryLeftBehind"] != nil {
			t.Fatalf("archive %s: %+v", id, ack)
		}
	}
	if !workspace.IsWorktreeCheckoutPresent(dir) {
		t.Fatal("last run disposed the managed worktree")
	}
	trees, err := workspace.Git(t.Context(), dir, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(trees, "worktree ") != 2 {
		t.Fatalf("registrations %q: %v", trees, err)
	}
}
