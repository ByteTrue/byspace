package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// createTestWorktree makes a repository plus a worktree under the server's worktrees base, the
// layout the daemon creates. Returns the worktree path.
func createTestWorktree(t *testing.T, srv *Server) string {
	t.Helper()
	repo := t.TempDir()
	gitInit(t, repo)
	base := srv.worktreesBaseDir()
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "worktree", "add", "-q", "-b", "feature/x", filepath.Join(base, filepath.Base(repo), "feature-x"))
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	return filepath.Join(base, filepath.Base(repo), "feature-x")
}

func TestAdoptWorktreePlacementClassifiesExternalLinkedWorktree(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	repo, wt := createExternalTestWorktree(t)

	rec := &store.WorkspaceRecord{
		WorkspaceID: "ws_external", ProjectID: "p", Cwd: wt, Kind: "local_checkout",
		DisplayName: "feature", CreatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.adoptWorktreePlacement(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if rec.Kind != "worktree" {
		t.Fatalf("kind = %q, want worktree", rec.Kind)
	}
	if rec.IsBySpaceOwnedWorktree {
		t.Fatal("adopt claimed ownership of an external worktree")
	}
	if rec.WorktreeRoot == nil || !pathutil.AreEquivalent(*rec.WorktreeRoot, wt) {
		t.Fatalf("worktree root = %v, want %s", rec.WorktreeRoot, wt)
	}
	if rec.MainRepoRoot == nil || !pathutil.AreEquivalent(*rec.MainRepoRoot, repo) {
		t.Fatalf("main repo root = %v, want %s", rec.MainRepoRoot, repo)
	}
}

// A BySpace-owned worktree is deleted once its last workspace is archived. The Node daemon derived
// this from the scope plus the records on disk; the Go port only deleted when the client sent
// deleteWorktreeFromDisk, which no client ever does, so worktrees accumulated forever.
func TestArchiveWorkspacesDeletesUnreferencedWorktree(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	wtPath := createTestWorktree(t, srv)
	repoRoot := workspace.WorktreeMainRepoRoot(context.Background(), wtPath)
	if repoRoot == "" {
		t.Fatal("worktree is not attached to a repository")
	}

	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_1", ProjectID: "p", Cwd: wtPath, Kind: "worktree",
		DisplayName: "w", CreatedAt: "2026-01-01T00:00:00Z",
		WorktreeRoot: &wtPath, MainRepoRoot: &repoRoot, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}

	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_1"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("directory left behind: %s", message.Reason)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("worktree still on disk: %v", err)
	}
}

func TestArchiveWorkspacesRemovesStaleOwnedWorktreeDirectory(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	stale := filepath.Join(srv.worktreesBaseDir(), "reading-desk", "feat-tags")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_stale", ProjectID: "p", Cwd: stale, Kind: "worktree",
		DisplayName: "main", CreatedAt: "2026-01-01T00:00:00Z",
		WorktreeRoot: &stale, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_stale"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("stale worktree cleanup message=%v, want removed", message)
	}
	if rec, ok := srv.workspaceRecord("ws_stale"); !ok || rec.ArchivedAt == nil {
		t.Fatalf("stale workspace record was not archived: %+v", rec)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale worktree directory still exists: %v", err)
	}
}

// A nested workspace on the same worktree keeps the directory alive. ADR-0001 allows only one
// active workspace per directory, so the remaining reference is a workspace on a subdirectory
// backed by the same worktree; deleting on the first archive would destroy its working tree.
func TestArchiveWorkspacesKeepsWorktreeWithSiblingWorkspace(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	wtPath := createTestWorktree(t, srv)
	repoRoot := workspace.WorktreeMainRepoRoot(context.Background(), wtPath)
	if repoRoot == "" {
		t.Fatal("worktree is not attached to a repository")
	}
	nestedPath := filepath.Join(wtPath, "nested")

	for _, rec := range []store.WorkspaceRecord{
		{
			WorkspaceID: "ws_1", ProjectID: "p", Cwd: wtPath, Kind: "worktree",
			DisplayName: "w", CreatedAt: "2026-01-01T00:00:00Z",
			WorktreeRoot: &wtPath, MainRepoRoot: &repoRoot, IsBySpaceOwnedWorktree: true,
		},
		{
			WorkspaceID: "ws_2", ProjectID: "p", Cwd: nestedPath, Kind: "worktree",
			DisplayName: "w", CreatedAt: "2026-01-01T00:00:00Z",
			WorktreeRoot: &wtPath, MainRepoRoot: &repoRoot, IsBySpaceOwnedWorktree: true,
		},
	} {
		if err := srv.store.UpsertWorkspace(rec); err != nil {
			t.Fatal(err)
		}
	}

	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_1"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("no delete was expected, got: %s", message.Reason)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree of a live nested workspace was deleted: %v", err)
	}

	// The last reference is gone now, so the directory is garbage.
	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_2"}, "2026-02-02T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("directory left behind: %s", message.Reason)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("worktree still on disk: %v", err)
	}
}

func TestArchiveWorkspacesKeepsExternalLinkedWorktree(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	repo, wt := createExternalTestWorktree(t)
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_external", ProjectID: "p", Cwd: wt, Kind: "worktree",
		DisplayName: "feature", CreatedAt: "2026-01-01T00:00:00Z",
		WorktreeRoot: &wt, MainRepoRoot: &repo,
	}); err != nil {
		t.Fatal(err)
	}

	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_external"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("no delete was expected, got: %s", message.Reason)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("external linked worktree was deleted: %v", err)
	}
}

// A checkout the user made by hand is not BySpace's to delete, however it is anchored.
func TestArchiveWorkspacesKeepsForeignCheckout(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	dir := t.TempDir()
	gitInit(t, dir)

	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_1", ProjectID: "p", Cwd: dir, Kind: "local_checkout",
		DisplayName: "w", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	if message, err := srv.archiveWorkspaces(context.Background(), []string{"ws_1"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("archiveWorkspaces() error = %v", err)
	} else if message != nil {
		t.Fatalf("no delete was expected, got: %s", message.Reason)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("user-owned checkout was deleted: %v", err)
	}
}

// worktreeArchiveTargets decides what a workspace.worktree.archive.request covers. scope "worktree"
// takes every workspace matching the checked-out worktree; the default takes exactly one,
// preferring the record that calls itself a worktree.
func TestWorktreeArchiveTargetsScope(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	worktreeRoot := t.TempDir()
	dirA, dirB := filepath.Join(worktreeRoot, "a"), filepath.Join(worktreeRoot, "b")
	for _, dir := range []string{dirA, dirB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	branch := "feature"

	for _, rec := range []store.WorkspaceRecord{
		{WorkspaceID: "ws_dir", ProjectID: "p1", Cwd: dirA, Kind: "directory", DisplayName: "d", CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &worktreeRoot, Branch: &branch},
		{WorkspaceID: "ws_wt", ProjectID: "p2", Cwd: dirB, Kind: "worktree", DisplayName: "w", CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &worktreeRoot, Branch: &branch},
	} {
		if err := srv.store.UpsertWorkspace(rec); err != nil {
			t.Fatal(err)
		}
	}

	one := srv.worktreeArchiveTargets("", worktreeRoot, branch, "", "")
	if len(one) != 1 || one[0] != "ws_wt" {
		t.Fatalf("default scope = %v, want [ws_wt]", one)
	}
	all := srv.worktreeArchiveTargets("", worktreeRoot, branch, "", "worktree")
	if len(all) != 2 {
		t.Fatalf("worktree scope = %v, want both records", all)
	}
	named := srv.worktreeArchiveTargets("", worktreeRoot, branch, "ws_dir", "worktree")
	if len(named) != 1 || named[0] != "ws_dir" {
		t.Fatalf("explicit workspaceId = %v, want [ws_dir]", named)
	}
}

func TestArchiveSkipsTeardownAfterCheckoutReplacement(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := createTestWorktree(t, srv)
	_, owner, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	previous := store.UntrustedSource{Kind: "change_request", HeadRepository: "fork/project", CheckoutID: "before"}
	owner.ApprovedSource = &previous
	if err := srv.store.UpsertWorkspace(owner); err != nil {
		t.Fatal(err)
	}
	current := previous
	current.CheckoutID = "replacement"
	if err := workspace.WriteWorktreeMetadata(dir, workspace.WorktreeMetadata{UntrustedSource: &current, BaseRefName: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), []byte(`{"worktree":{"teardown":["exit 7"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{owner.WorkspaceID}, true, "2026-12-01T00:00:00Z", "discard")()
	if result.err != nil || result.left != nil || !result.removedDirectory {
		t.Fatalf("replacement ran teardown or failed discard: %+v", result)
	}
}
