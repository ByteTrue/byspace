package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func gitInit(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", dir)
	setTestGitIdentity(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "f.txt"}, {"commit", "-qm", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		setTestGitIdentity(c)
		if err := c.Run(); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
}

func createExternalTestWorktree(t *testing.T) (repo string, wt string) {
	t.Helper()
	repo = t.TempDir()
	gitInit(t, repo)
	wt = filepath.Join(t.TempDir(), "feature")
	cmd := exec.Command("git", "worktree", "add", "-q", "-b", "feature/external", wt)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	return repo, wt
}

// A directory that becomes a repository must stop being classified as a plain directory, and a
// branch switched outside the app must show up in the record.
func TestReconcileWorkspacePlacementPicksUpGitFacts(t *testing.T) {
	dir := t.TempDir()
	rec := store.WorkspaceRecord{
		WorkspaceID: "wks_1", ProjectID: "p", Cwd: dir, Kind: "directory",
		DisplayName: "d", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}

	// Not a repository yet: nothing to reconcile.
	if _, changed := reconcileWorkspacePlacement(context.Background(), rec); changed {
		t.Fatal("a plain directory has no git facts to change")
	}

	gitInit(t, dir)
	next, changed := reconcileWorkspacePlacement(context.Background(), rec)
	if !changed {
		t.Fatal("making the directory a repository must be recorded")
	}
	if next.Kind != "local_checkout" {
		t.Fatalf("kind = %q, want local_checkout", next.Kind)
	}
	if next.Branch == nil {
		t.Fatal("branch should be recorded once the directory is a repository")
	}

	// Switching branches on disk is picked up on the next reconciliation.
	co := exec.Command("git", "checkout", "-qb", "feature/x")
	co.Dir = dir
	if err := co.Run(); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	after, changed := reconcileWorkspacePlacement(context.Background(), next)
	if !changed {
		t.Fatal("a branch switch outside the app must be reconciled")
	}
	if after.Branch == nil || *after.Branch != "feature/x" {
		t.Fatalf("branch = %v, want feature/x", after.Branch)
	}
}

func TestReconcileWorkspacePlacementPreservesExternalLinkedWorktree(t *testing.T) {
	_, wt := createExternalTestWorktree(t)

	next, _ := reconcileWorkspacePlacement(context.Background(), store.WorkspaceRecord{
		WorkspaceID: "w", Cwd: wt, Kind: "worktree", DisplayName: "feature",
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if next.Kind != "worktree" {
		t.Fatalf("kind = %q, want external linked worktree to stay a worktree", next.Kind)
	}
	if next.IsBySpaceOwnedWorktree {
		t.Fatal("reconcile claimed ownership of an external worktree")
	}
}

// An already-correct record must not be rewritten every tick: that would churn updatedAt and
// broadcast a workspace_update for every workspace on every rescan.
func TestStaleOwnedWorktreeDoesNotInheritEnclosingRepository(t *testing.T) {
	outer := t.TempDir()
	gitInit(t, outer)
	branch := "feat/tags"
	stale := filepath.Join(outer, "nested", "worktrees", "reading-desk", "feat-tags")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	status := workspace.GetCheckoutStatus(context.Background(), stale, "")
	if !status.IsGit {
		t.Fatal("test setup: git walks up into the enclosing repository")
	}

	rec := store.WorkspaceRecord{
		WorkspaceID: "wks_stale", ProjectID: "p", Cwd: stale, Kind: "worktree",
		DisplayName: "main", Branch: &branch, WorktreeRoot: &stale, IsBySpaceOwnedWorktree: true,
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if _, changed := reconcileWorkspacePlacement(context.Background(), rec); changed {
		t.Fatal("a stale worktree must not adopt the enclosing repository's facts")
	}
	rec.Kind = "directory"
	rec.Branch = nil
	next, changed := reconcileWorkspacePlacement(context.Background(), rec)
	if !changed || next.Kind != "worktree" {
		t.Fatalf("legacy stale worktree reconcile = %+v changed=%v, want worktree identity preserved", next, changed)
	}
	if next.Branch != nil {
		t.Fatalf("stale worktree adopted outer branch %q", *next.Branch)
	}

	srv := newIsolatedTestServer(t, t.TempDir())
	prj := store.ProjectRecord{ProjectID: "p", RootPath: outer, DisplayName: "reading-desk", Kind: "git", CreatedAt: "2026-01-01T00:00:00Z"}
	ws := rec
	ws.Kind = "worktree"
	ws.WorktreeRoot = &stale
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	srv.storeCheckoutGitRuntimeFromStatus(stale, workspace.GetCheckoutStatus(context.Background(), stale, ""))
	srv.refreshCheckoutDiffStat(context.Background(), stale)
	desc := srv.workspaceDescriptor(ws, prj)
	if desc["name"] != "feat-tags" {
		t.Fatalf("descriptor name = %v, want slug feat-tags", desc["name"])
	}
	if desc["workspaceKind"] != "worktree" {
		t.Fatalf("workspaceKind = %v, want worktree", desc["workspaceKind"])
	}
	if desc["gitRuntime"] != nil || desc["diffStat"] != nil {
		t.Fatalf("stale worktree leaked enclosing repo runtime: gitRuntime=%v diffStat=%v", desc["gitRuntime"], desc["diffStat"])
	}
	for _, cwd := range srv.prStatusCheckouts() {
		if cwd == stale {
			t.Fatal("stale worktree remained in PR/checkout observation targets")
		}
	}

	if err := os.RemoveAll(stale); err != nil {
		t.Fatal(err)
	}
	desc = srv.workspaceDescriptor(ws, prj)
	if desc["name"] != "feat-tags" || desc["workspaceKind"] != "worktree" || desc["gitRuntime"] != nil || desc["diffStat"] != nil {
		t.Fatalf("missing-directory stale worktree descriptor = %+v", desc)
	}
}

func TestReconcileWorkspacePlacementIdempotent(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	rec := store.WorkspaceRecord{
		WorkspaceID: "wks_1", ProjectID: "p", Cwd: dir, Kind: "local_checkout",
		DisplayName: "d", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	first, changed := reconcileWorkspacePlacement(context.Background(), rec)
	if !changed {
		t.Fatal("first pass should fill in branch/worktreeRoot")
	}
	if _, again := reconcileWorkspacePlacement(context.Background(), first); again {
		t.Fatal("a settled record must not report changes")
	}
}

func TestPlacementPreservesConcurrentWorkspacePatches(t *testing.T) {
	for _, mode := range []string{"switch", "rescan"} {
		t.Run(mode, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			dir := t.TempDir()
			gitInit(t, dir)
			_, ordinary, err := srv.ensureWorkspaceForCwd(dir)
			if err != nil {
				t.Fatal(err)
			}
			run, err := srv.store.CreateScheduledLocalWorkspace(dir, "scheduled")
			if err != nil {
				t.Fatal(err)
			}
			runGitOut(t, dir, "checkout", "-b", "next")
			ids := []string{ordinary.WorkspaceID, run.WorkspaceID}
			// Git status calls the fsmonitor synchronously after the placement scan
			// took its snapshot. Patch both identities before letting status finish.
			var patched atomic.Bool
			barrier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if patched.CompareAndSwap(false, true) {
					for _, id := range ids {
						_, err := srv.commands().updateWorkspace(workspaceUpdateInput{WorkspaceID: id, HasMetadata: true, Metadata: map[string]any{"label": id}})
						if err != nil {
							t.Error(err)
						}
					}
				}
				http.NotFound(w, r)
			}))
			defer barrier.Close()
			runGitOut(t, dir, "config", "core.fsmonitor", "git ls-remote "+barrier.URL+" >/dev/null 2>&1; exit 1;")
			if mode == "switch" {
				srv.refreshWorkspacePlacementAtCwd(t.Context(), dir)
			} else {
				srv.reconcileAllWorkspacePlacements(t.Context())
			}
			if !patched.Load() {
				t.Fatal("status did not reach patch barrier")
			}
			for _, id := range ids {
				got := srv.findWorkspaceRecord(id)
				if got == nil || got.Branch == nil || *got.Branch != "next" || got.Metadata["label"] != id {
					t.Errorf("lost branch or metadata for %s: %+v", id, got)
				}
			}
		})
	}
}
