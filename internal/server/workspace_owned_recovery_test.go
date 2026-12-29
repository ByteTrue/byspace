package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestManagedWorkspaceRecovery(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ws := archiveManagedWorkspace(t, srv)
	if err := os.Remove(ws.Cwd); err != nil {
		t.Fatal(err)
	}
	inspect := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", ws.WorkspaceID))
	state, _ := inspect["state"].(map[string]any)
	if state["action"] != "restore" {
		t.Fatalf("inspect: %v", inspect)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != true {
		t.Fatalf("restore: %v", r)
	}
	entries, err := os.ReadDir(ws.Cwd)
	if err != nil || len(entries) != 0 {
		t.Fatalf("restored contents: %v, %v", entries, err)
	}
	active, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || active.Cwd != ws.Cwd || !active.IsManagedDirectory() || active.ArchivedAt != nil || active.Kind != "directory" || active.Branch != nil {
		t.Fatalf("restored: %+v", active)
	}
}

func TestDetachedWorkspaceRecovery(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	seed := t.TempDir()
	gitInit(t, seed)
	bare := filepath.Join(t.TempDir(), "origin.git")
	runServerGit(t, seed, "clone", "--bare", seed, bare)
	repo := filepath.Join(t.TempDir(), "checkout")
	runServerGit(t, seed, "clone", bare, repo)
	commit, err := workspace.Git(t.Context(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	runServerGit(t, repo, "commit", "--allow-empty", "-m", "advance")
	cwd := filepath.Join(srv.worktreesBaseDir(), filepath.Base(repo), "detached")
	runServerGit(t, repo, "worktree", "add", "--detach", cwd, commit)
	_, ws, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); r["error"] != nil || r["archivedAt"] == nil {
		t.Fatalf("archive: %v", r)
	}
	archived, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || !archived.IsBySpaceOwnedWorktree || archived.Branch != nil || archived.DisplayName == commit || !strings.HasPrefix(commit, archived.DisplayName) || archived.DisplayName == "" {
		t.Fatalf("detached metadata: %+v", archived)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("worktree not removed: %v", err)
	}
	state := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", ws.WorkspaceID))["state"].(map[string]any)
	if state["reason"] != "worktree_branch_missing" {
		t.Fatalf("inspect: %v", state)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != false || r["error"] == nil {
		t.Fatalf("restore: %v", r)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("unexpected checkout: %v", err)
	}
}

func TestManagedWorkspaceRecoveryInsideRepository(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	home := filepath.Join(repo, "daemon")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, home)
	if _, _, err := srv.ensureWorkspaceForCwd(repo); err != nil {
		t.Fatal(err)
	}
	created, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"})
	if err != nil {
		t.Fatal(err)
	}
	ws := created.Workspace
	note := filepath.Join(ws.Cwd, "note")
	if err := os.WriteFile(note, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); r["archivedAt"] == nil {
		t.Fatalf("archive: %v", r)
	}
	state := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", ws.WorkspaceID))["state"].(map[string]any)
	if state["action"] != "unarchive" {
		t.Fatalf("inspect: %v", state)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != true {
		t.Fatalf("restore: %v", r)
	}
	if data, err := os.ReadFile(note); err != nil || string(data) != "keep" {
		t.Fatalf("note: %q, %v", data, err)
	}
}

func archiveManagedWorkspace(t *testing.T, srv *Server) store.WorkspaceRecord {
	t.Helper()
	created, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"})
	if err != nil {
		t.Fatal(err)
	}
	ws := created.Workspace
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); r["error"] != nil || r["archivedAt"] == nil {
		t.Fatalf("archive: %v", r)
	}
	archived, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || archived.ArchivedAt == nil {
		t.Fatalf("archive not saved: %+v", archived)
	}
	return archived
}

func TestManagedWorkspaceRecoveryRefusesUnsafePaths(t *testing.T) {
	for _, which := range []string{"wrong location", "linked parent", "linked leaf", "unowned"} {
		t.Run(which, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			ws := archiveManagedWorkspace(t, srv)
			if err := os.Remove(ws.Cwd); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			switch which {
			case "wrong location":
				ws.Cwd = filepath.Join(outside, ws.WorkspaceID)
			case "unowned":
				ws.IsBySpaceOwnedDirectory = false
			case "linked parent":
				parent := filepath.Dir(ws.Cwd)
				if err := os.Remove(parent); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, parent); err != nil {
					t.Skipf("directory links unavailable: %v", err)
				}
			case "linked leaf":
				if err := os.Symlink(outside, ws.Cwd); err != nil {
					t.Skipf("directory links unavailable: %v", err)
				}
			}
			if err := srv.store.UpsertWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != false || r["error"] == nil {
				t.Fatalf("restore: %v", r)
			}
			if rec, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || rec.ArchivedAt == nil {
				t.Fatalf("unsafe activation: %+v", rec)
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("outside: %v, %v", entries, err)
			}
		})
	}
}

func TestWorktreeRecoveryRetriesAfterConflicts(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	ws, repo := seedArchivedWorktree(t, srv)
	restore := func() map[string]any {
		return archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID))
	}
	moved := filepath.Join(filepath.Dir(repo), "moved-repository")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	if r := restore(); r["accepted"] != false || r["error"] == nil {
		t.Fatalf("missing repository: %v", r)
	}
	if err := os.Rename(moved, repo); err != nil {
		t.Fatal(err)
	}
	occupied := ws
	occupied.WorkspaceID = "occupant"
	occupied.Cwd = filepath.Join(filepath.Dir(ws.Cwd), "other")
	occupied.WorktreeRoot = &occupied.Cwd
	if err := srv.store.UpsertWorkspace(occupied); err != nil {
		t.Fatal(err)
	}
	if r := restore(); r["conflictingWorkspaceId"] != occupied.WorkspaceID || r["accepted"] != false {
		t.Fatalf("occupied branch: %v", r)
	}
	if _, err := os.Stat(ws.Cwd); !os.IsNotExist(err) {
		t.Fatalf("unexpected checkout: %v", err)
	}
	if _, err := srv.store.ArchiveWorkspace(occupied.WorkspaceID, "2026-02-02T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if r := restore(); r["accepted"] != true {
		t.Fatalf("retry: %v", r)
	}
	if branch, err := workspace.BranchName(t.Context(), ws.Cwd); err != nil || branch != "feature/x" {
		t.Fatalf("branch: %q, %v", branch, err)
	}
}

func TestManagedWorkspaceRecoveryRequiresFreeDirectory(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ws := archiveManagedWorkspace(t, srv)
	if err := os.Remove(ws.Cwd); err != nil {
		t.Fatal(err)
	}
	occupant := store.WorkspaceRecord{WorkspaceID: "occupant", Cwd: ws.Cwd, Kind: "directory"}
	if err := srv.store.UpsertWorkspace(occupant); err != nil {
		t.Fatal(err)
	}
	restore := func() map[string]any {
		return archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID))
	}
	if r := restore(); r["accepted"] != false || r["conflictingWorkspaceId"] != occupant.WorkspaceID {
		t.Fatalf("occupied: %v", r)
	}
	if _, err := os.Stat(ws.Cwd); !os.IsNotExist(err) {
		t.Fatalf("created occupied path: %v", err)
	}
	if _, err := srv.store.ArchiveWorkspace(occupant.WorkspaceID, "2026-02-02T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if r := restore(); r["accepted"] != true {
		t.Fatalf("retry: %v", r)
	}
}
