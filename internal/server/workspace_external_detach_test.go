package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// An external checkout can detach HEAD before the daemon observes the change.
// A previously recorded branch must not decide which files come back.
func TestWorkspaceRecoveryAfterExternalDetach(t *testing.T) {
	testutil.IsolateFileGit(t)
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00Z")
	srv := newIsolatedTestServer(t, t.TempDir())
	seed := t.TempDir()
	gitInit(t, seed)
	bare := filepath.Join(t.TempDir(), "origin.git")
	runServerGit(t, seed, "clone", "--bare", seed, bare)
	repo := filepath.Join(t.TempDir(), "checkout")
	runServerGit(t, seed, "clone", bare, repo)
	const branch = "w32-topic"
	cwd := filepath.Join(srv.worktreesBaseDir(), filepath.Base(repo), branch)
	runServerGit(t, repo, "worktree", "add", "-b", branch, cwd, "HEAD")
	_, ws, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil || ws.Branch == nil || *ws.Branch != branch {
		t.Fatalf("register branch: %+v, %v", ws, err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := workspace.Git(t.Context(), dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}
	a := git(cwd, "rev-parse", "HEAD")
	runServerGit(t, cwd, "checkout", "--detach", a)
	if err := os.WriteFile(filepath.Join(repo, "only-at-B"), []byte("B"), 0o600); err != nil {
		t.Fatal(err)
	}
	runServerGit(t, repo, "add", "only-at-B")
	runServerGit(t, repo, "commit", "-m", "advance former branch")
	b := git(repo, "rev-parse", "HEAD")
	ref := "refs/heads/" + branch
	runServerGit(t, repo, "update-ref", ref, b, a)
	if a == b || git(repo, "rev-parse", ref) != b || git(cwd, "rev-parse", "HEAD") != a || git(cwd, "rev-parse", "--abbrev-ref", "HEAD") != "HEAD" {
		t.Fatal("fixture must be detached at A with former branch at B")
	}
	t.Logf("registered=%s detached A=%s former branch B=%s", branch, a, b)
	rpc := func(operation string) map[string]any {
		t.Helper()
		return archiveResponse(t, sendArchiveOperation(t, srv, operation, ws.WorkspaceID))
	}
	if r := rpc(archiveOperation); r["error"] != nil || r["archivedAt"] == nil {
		t.Fatalf("archive: %v", r)
	}
	if _, err := os.Lstat(cwd); !os.IsNotExist(err) {
		t.Fatalf("archive did not remove backing checkout: %v", err)
	}
	state, ok := rpc("workspace.recovery.inspect.request")["state"].(map[string]any)
	if !ok {
		t.Fatal("missing recovery state")
	}
	restore := rpc(restoreOperation)
	t.Logf("inspect=%v restore=%v", state, restore)
	saved, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || saved.Cwd != cwd {
		t.Fatalf("workspace identity changed: %+v", saved)
	}
	if state["kind"] == "unavailable" {
		reason, _ := state["reason"].(string)
		message, _ := restore["error"].(string)
		if reason == "" || message == "" || restore["accepted"] != false || saved.ArchivedAt == nil {
			t.Fatalf("expected explicit refusal with archive intact: %v, %v", state, restore)
		}
		if _, err := os.Lstat(cwd); !os.IsNotExist(err) {
			t.Fatalf("refusal left a checkout: %v", err)
		}
		return
	}
	if state["kind"] != "recoverable" || restore["accepted"] != true || restore["error"] != nil || saved.ArchivedAt != nil {
		t.Fatalf("expected exact recovery or explicit unavailability: %v, %v", state, restore)
	}
	head := git(cwd, "rev-parse", "HEAD")
	name := git(cwd, "rev-parse", "--abbrev-ref", "HEAD")
	if head != a || name != "HEAD" {
		t.Fatalf("restored %s at %s, want detached A=%s or explicit unavailability, never B=%s", name, head, a, b)
	}
}
