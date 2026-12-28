package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func isolateRemoteCheckoutGit(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
}

func TestWorkspaceCheckoutRemoteBranch(t *testing.T) {
	isolateRemoteCheckoutGit(t)
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	const branch = "release/next"
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, repo, "remote", "add", "origin", remote)
	runGitOut(t, repo, "push", "origin", "HEAD:refs/heads/"+branch)
	cached := runGitOut(t, repo, "rev-parse", "refs/remotes/origin/"+branch)
	runGitOut(t, repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "--allow-empty", "-m", "new origin tip")
	runGitOut(t, remote, "fetch", "--no-tags", repo, "HEAD:refs/heads/"+branch)
	if got := runGitOut(t, repo, "rev-parse", "refs/remotes/origin/"+branch); got != cached {
		t.Fatalf("fixture changed cached tracking ref: %s", got)
	}
	runGitOut(t, repo, "branch", "unrelated-local", cached)
	runGitOut(t, repo, "symbolic-ref", "refs/remotes/origin/"+branch, "refs/heads/unrelated-local")
	runGitOut(t, repo, "config", "branch.autoSetupMerge", "always")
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
	if got := runGitOut(t, repo, "rev-parse", "refs/heads/unrelated-local"); got != cached {
		t.Fatalf("fetch followed a remote-tracking alias and advanced unrelated local work: %s", got)
	}
	if got := runGitOut(t, repo, "for-each-ref", "refs/byspace/worktree-fetch"); got != "" {
		t.Fatalf("checkout leaked a temporary fetch ref: %s", got)
	}
	if got := runGitOut(t, remote, "rev-parse", "refs/heads/"+branch); strings.TrimSpace(got) != want {
		t.Fatalf("checkout unexpectedly changed the remote: %s", got)
	}
}

func TestWorkspaceCheckoutBranchRetainsRegisteredWorktreeOnConflict(t *testing.T) {
	isolateRemoteCheckoutGit(t)
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	runGitOut(t, repo, "branch", "already-registered")
	var path string
	srv.beforeWorktreeWorkspaceRegister = func(target string) {
		path = target
		if err := os.WriteFile(filepath.Join(target, "local.txt"), []byte("keep local work"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := srv.store.EnsureWorkspaceForCwd(target); err != nil {
			t.Fatal(err)
		}
	}
	created, _, err := srv.createWorktreeWorkspace(t.Context(), repo, workspace.WorktreeIntentInput{
		Action: "checkout", RefName: "already-registered", WorktreeSlug: "retain-checkout",
	}, nil)
	if err == nil || created.WorkspaceID != "" || path == "" {
		t.Fatalf("unexpected creation result: %+v, %v", created, err)
	}
	got, readErr := os.ReadFile(filepath.Join(path, "local.txt"))
	if readErr != nil || string(got) != "keep local work" {
		t.Fatalf("registration rollback did not preserve the existing workspace: %q, %v", got, readErr)
	}
	if got := runGitOut(t, path, "symbolic-ref", "HEAD"); got != "refs/heads/already-registered" {
		t.Fatalf("registration rollback changed HEAD: %s", got)
	}
}

func TestWorkspaceCheckoutBranchRejectsDetachedHEAD(t *testing.T) {
	isolateRemoteCheckoutGit(t)
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	runGitOut(t, repo, "branch", "hook-topic")
	hooks := t.TempDir()
	runGitOut(t, repo, "config", "core.hooksPath", filepath.ToSlash(hooks))
	const script = `#!/bin/sh
git update-ref --no-deref HEAD "$(git rev-parse HEAD)" || exit 1
printf 'keep' > local.txt
`
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	target, _, err := workspace.WorktreePath(t.Context(), repo, srv.worktreesBaseDir(), "detach-guard")
	if err != nil {
		t.Fatal(err)
	}
	created, _, err := srv.createWorktreeWorkspace(t.Context(), repo, workspace.WorktreeIntentInput{
		Action: "checkout", RefName: "hook-topic", WorktreeSlug: "detach-guard",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "did not attach HEAD") || created.WorkspaceID != "" {
		t.Fatalf("detached HEAD reported as a workspace: %+v, %v", created, err)
	}
	got, readErr := os.ReadFile(filepath.Join(target, "local.txt"))
	if readErr != nil || string(got) != "keep" {
		t.Fatalf("checkout rollback removed hook output: %q, %v", got, readErr)
	}
	records, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.Cwd == target {
			t.Fatalf("detached checkout was registered: %+v", record)
		}
	}
}

func TestWorkspaceCheckoutBranchRechecksHEADBeforeRegistration(t *testing.T) {
	isolateRemoteCheckoutGit(t)
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	runGitOut(t, repo, "branch", "late-detach")
	srv.beforeWorktreeWorkspaceRegister = func(path string) {
		runGitOut(t, path, "update-ref", "--no-deref", "HEAD", runGitOut(t, path, "rev-parse", "HEAD"))
	}
	created, _, err := srv.createWorktreeWorkspace(t.Context(), repo, workspace.WorktreeIntentInput{
		Action: "checkout", RefName: "late-detach", WorktreeSlug: "late-detach",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "HEAD is no longer") || created.WorkspaceID != "" {
		t.Fatalf("registration accepted a changed HEAD: %+v, %v", created, err)
	}
}
