package server

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceCheckoutRemoteBranch(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	const branch = "release/next"
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, repo, "remote", "add", "origin", remote)
	runGitOut(t, repo, "push", "origin", "HEAD:refs/heads/"+branch)
	// A same-name tag cannot supply or replace the checkout branch.
	runGitOut(t, repo, "tag", branch)
	want := runGitOut(t, remote, "rev-parse", "refs/heads/"+branch)
	workspace := createTestWorktreeWorkspace(t, srv, repo, map[string]any{
		"action": "checkout", "refName": branch, "worktreeSlug": "release-checkout",
	})
	if got := runGitOut(t, workspace.Cwd, "symbolic-ref", "--quiet", "HEAD"); got != "refs/heads/"+branch {
		t.Fatalf("HEAD = %q, want local %s", got, branch)
	}
	if workspace.Branch == nil || *workspace.Branch != branch {
		t.Fatalf("incorrect registered workspace branch: %+v", workspace)
	}
	if got := runGitOut(t, repo, "rev-parse", "refs/heads/"+branch); got != want {
		t.Fatalf("start commit = %s, want remote commit %s", got, want)
	}
	if got := runGitOut(t, repo, "for-each-ref", "--format=%(upstream)", "refs/heads/"+branch); got != "" {
		t.Fatalf("origin checkout unexpectedly configured an upstream: %s", got)
	}
	runGitOut(t, workspace.Cwd, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "local work")
	head := runGitOut(t, workspace.Cwd, "rev-parse", "HEAD")
	if got := runGitOut(t, repo, "rev-parse", "refs/heads/"+branch); got != head || got == want {
		t.Fatalf("local commit did not advance the selected branch: %s", got)
	}
	if got := runGitOut(t, remote, "rev-parse", "refs/heads/"+branch); strings.TrimSpace(got) != want {
		t.Fatalf("checkout unexpectedly changed the remote: %s", got)
	}
}
