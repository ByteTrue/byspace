package server

import (
	"errors"
	"os"
	"path/filepath"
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
		restarted := &Server{store: store.New(home)}
		log, err := restarted.store.GetSchedule(sched.ID)
		if err != nil || log == nil || len(log.Runs) != len(sched.Runs) {
			t.Fatalf("run log: %v %v", log, err)
		}
		pending := log.Runs[len(log.Runs)-1]
		if pending.ID != run || pending.WorkspaceID == nil || pending.AgentID != nil {
			t.Fatalf("before launch: %+v", pending)
		}
		saved := workspaceByID(t, restarted, *pending.WorkspaceID)
		agentID := "agent-" + run
		if saved.ScheduledRunID != run || saved.Cwd != dir || saved.ProjectID != project.ProjectID || saved.IsBySpaceOwnedWorktree || saved.IsBySpaceOwnedDirectory {
			t.Fatalf("invalid placement %+v", saved)
		}
		if err := restarted.store.UpsertAgent(store.AgentRecord{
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
	srv := &Server{store: store.New(home)}
	records, err := srv.store.ListWorkspaces()
	if err != nil || len(records) != 3 {
		t.Fatalf("records %v: %v", records, err)
	}
	for _, ws := range records {
		diff, err := workspace.Git(t.Context(), ws.Cwd, "diff")
		if err != nil || !strings.Contains(diff, "+shared edit") {
			t.Fatalf("diff %q: %v", diff, err)
		}
		if ws.WorkspaceID == ordinary.WorkspaceID {
			continue
		}
		if name := buildWorkspaceDescriptor(ws, project)["name"]; name != ws.ScheduledRunID+" · "+*ordinary.Branch {
			t.Errorf("indistinguishable row for %s", ws.ScheduledRunID)
		}
		if _, err := srv.store.PlanWorkspaceArchive([]store.WorkspaceRecord{ws}, nil); err == nil {
			t.Error("scheduled workspace eligible for checkout teardown")
		}
		agents, err := srv.store.ListByWorkspace(ws.WorkspaceID)
		if err != nil || len(agents) != 1 || agents[0].ID != "agent-"+ws.ScheduledRunID {
			t.Fatalf("agents %v: %v", agents, err)
		}
		scope := srv.newScopeChecker(&sessionAccessScope{WorkspaceIDs: []string{ws.WorkspaceID}})
		if !scope.allowsAgent(agents[0].ID) || scope.allowsAgent("agent-run-a") == scope.allowsAgent("agent-run-b") || scope.allowsAgentLocation("", dir) {
			t.Fatal("incorrect Agent scope")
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
	if _, ok := srv.findActiveWorkspaceByDirectory(dir); ok {
		t.Error("legacy lookup selected a run")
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
}
