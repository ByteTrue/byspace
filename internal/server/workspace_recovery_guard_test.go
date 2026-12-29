package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestDetachedRecoveryRefusesReplacementAfterRestart(t *testing.T) {
	testutil.IsolateFileGit(t)
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	cwd := createTestWorktree(t, srv)
	repo := workspace.WorktreeMainRepoRoot(t.Context(), cwd)
	_, ws, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	id := ws.WorkspaceID
	a := runGitOut(t, cwd, "rev-parse", "HEAD")
	runServerGit(t, cwd, "checkout", "--detach", a)
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, id)); r["archivedAt"] == nil {
		t.Fatal(r)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	runServerGit(t, repo, "commit", "--allow-empty", "-m", "replacement")
	b := runGitOut(t, repo, "rev-parse", "HEAD")
	runServerGit(t, repo, "worktree", "add", "-b", "replacement", cwd, b)
	for _, dir := range []string{repo, cwd} {
		if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := runGitOut(t, repo, "worktree", "list", "--porcelain")
	srv = newIsolatedTestServer(t, home)
	state := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", id))["state"].(map[string]any)
	r := restoreWithAction(t, srv, id, recoveryActionUnarchive)
	saved, ok := srv.workspaceRecord(id)
	t.Logf("A=%s B=%s inspect=%v restore=%v", a, b, state, r)
	if !ok || saved.ArchivedAt == nil || saved.Branch != nil {
		t.Fatal("archive identity changed")
	}
	if a == b || state["reason"] != "worktree_branch_missing" || r["accepted"] != false || r["error"] == nil {
		t.Fatal("expected explicit refusal with archive intact")
	}
	if before != runGitOut(t, repo, "worktree", "list", "--porcelain") {
		t.Fatal("registration changed")
	}
	for _, dir := range []string{repo, cwd} {
		if data, err := os.ReadFile(filepath.Join(dir, "keep")); err != nil || string(data) != "keep" {
			t.Fatal("lost files", err)
		}
	}
}

func restoreWithAction(t *testing.T, srv *Server, id, action string) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	raw := request(t, map[string]any{"requestId": "restore", "workspaceId": id, "expectedAction": action})
	srv.handleWorkspaceMutation(t.Context(), sink, restoreOperation, raw)()
	return decodeLastSessionPayload(t, sink, "workspace.recovery.restore.response")
}

func TestStaleUnarchiveCannotCreateDirectory(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	ws := archiveManagedWorkspace(t, srv)
	state, err := srv.resolveWorkspaceRecovery(ws.WorkspaceID)
	if err != nil || state["action"] != "unarchive" {
		t.Fatal(state, err)
	}
	if err := os.Remove(ws.Cwd); err != nil {
		t.Fatal(err)
	}
	r := restoreWithAction(t, srv, ws.WorkspaceID, recoveryActionUnarchive)
	saved, _ := srv.workspaceRecord(ws.WorkspaceID)
	if _, err := os.Stat(ws.Cwd); !os.IsNotExist(err) || saved.ArchivedAt == nil || r["actionChanged"] != true || r["accepted"] != false || r["error"] == nil {
		t.Fatalf("stale unarchive: %v stat=%v", r, err)
	}
	if r := restoreWithAction(t, srv, ws.WorkspaceID, recoveryActionRestore); r["accepted"] != true {
		t.Fatal(r)
	}
}

func TestArchiveRefusesCleanRebaseStop(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv, ws := newArchiveHeadFixture(t)
	cwd := ws.Cwd
	runServerGit(t, cwd, "config", "user.name", "Fixture")
	runServerGit(t, cwd, "config", "user.email", "fixture@example.invalid")
	runServerGit(t, cwd, "commit", "--allow-empty", "-m", "local")
	if _, err := workspace.Git(t.Context(), cwd, "rebase", "--exec", "false", "HEAD~1"); err == nil {
		t.Fatal("expected rebase stop")
	}
	if runGitOut(t, cwd, "status", "--porcelain") != "" || runGitOut(t, cwd, "rev-parse", "--abbrev-ref", "HEAD") != "HEAD" {
		t.Fatal("need clean detached checkout")
	}
	dir, _, err := workspace.ResolveGitDirs(t.Context(), cwd)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "rebase-merge", "head-name")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	saved, _ := srv.workspaceRecord(ws.WorkspaceID)
	if _, err := os.Stat(marker); err != nil || saved.ArchivedAt != nil || r["error"] == nil {
		t.Fatalf("archive during rebase: %v marker=%v", r, err)
	}
}
