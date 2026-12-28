package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Creating a worktree copies the whole checkout and can take far longer than a local read. The
// 10s local budget killed `git worktree add` halfway on a real Windows repository, leaving a
// locked partial worktree and surfacing git's progress output as the error.
func TestGitCommandTimeoutGivesMutationsTheLongBudget(t *testing.T) {
	if gitMutationTimeout < 120*time.Second {
		t.Fatalf("gitMutationTimeout = %s, want at least 2m", gitMutationTimeout)
	}
	for _, args := range [][]string{
		{"worktree", "add", "-b", "branch", "path"},
		{"worktree", "remove", "--force", "path"},
		{"-c", "status.showUntrackedFiles=normal", "worktree", "remove", "--", "path"},
		{"checkout", "main"},
		{"merge", "--no-edit", "main"},
		{"commit", "-m", "message"},
		{"reset", "--hard", "HEAD"},
	} {
		if got := gitCommandTimeout(args); got != gitMutationTimeout {
			t.Errorf("gitCommandTimeout(%v) = %s, want %s", args, got, gitMutationTimeout)
		}
	}
	if got := gitCommandTimeout([]string{"worktree", "prune"}); got != gitPruneTimeout {
		t.Errorf("worktree prune timeout = %s, want %s", got, gitPruneTimeout)
	}
	if got := gitCommandTimeout([]string{"worktree", "list", "--porcelain"}); got != gitLocalTimeout {
		t.Errorf("worktree list timeout = %s, want %s", got, gitLocalTimeout)
	}
	if got := gitCommandTimeout([]string{"fetch", "origin"}); got != gitNetworkTimeout {
		t.Errorf("fetch timeout = %s, want %s", got, gitNetworkTimeout)
	}
	if got := gitCommandTimeout([]string{"status", "--porcelain"}); got != gitLocalTimeout {
		t.Errorf("status timeout = %s, want %s", got, gitLocalTimeout)
	}
}

// A canceled check must not read as "the branch does not exist": the cleanup path would delete a
// pre-existing branch.
func TestLocalBranchExistsPropagatesErrors(t *testing.T) {
	repo := t.TempDir()
	runGitSetup(t, repo, "init", "-b", "main")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if exists, err := LocalBranchExists(ctx, repo, "main"); err == nil || exists {
		t.Fatalf("LocalBranchExists(canceled) = %v, %v; want error", exists, err)
	}
}

// A killed `git worktree add` leaves the worktree locked "initializing" with an index.lock. The
// cleanup has to remove it with a fresh context and drop the branch the failed add created.
func TestCleanupFailedWorktreeAddRemovesLockedPartialCheckout(t *testing.T) {
	repo := t.TempDir()
	runGitSetup(t, repo, "init", "-b", "main")
	runGitSetup(t, repo, "config", "user.email", "test@example.com")
	runGitSetup(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, repo, "add", "README.md")
	runGitSetup(t, repo, "commit", "-m", "init")

	wtPath := filepath.Join(t.TempDir(), "partial")
	runGitSetup(t, repo, "worktree", "add", "-b", "partial-branch", wtPath)
	adminDir := filepath.Join(repo, ".git", "worktrees", "partial")
	if err := os.WriteFile(filepath.Join(adminDir, "locked"), []byte("initializing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adminDir, "index.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cleanupFailedWorktreeAdd(context.Background(), repo, wtPath, "partial-branch", true, true)

	if !pathAbsent(wtPath) {
		t.Fatalf("partial worktree still exists at %s", wtPath)
	}
	exists, err := LocalBranchExists(context.Background(), repo, "partial-branch")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("branch created by the failed worktree add was left behind")
	}
}

// A failed create must not delete a branch that already existed before the attempt.
func TestFailedWorktreeCreateKeepsPreExistingBranch(t *testing.T) {
	repo := t.TempDir()
	runGitSetup(t, repo, "init", "-b", "main")
	runGitSetup(t, repo, "config", "user.email", "test@example.com")
	runGitSetup(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, repo, "add", "README.md")
	runGitSetup(t, repo, "commit", "-m", "init")
	runGitSetup(t, repo, "branch", "taken")

	worktreesDir := t.TempDir()
	if _, _, err := createWorktree(context.Background(), repo, worktreesDir, "slug", "taken", "main"); err == nil {
		t.Fatal("worktree add with an existing branch unexpectedly succeeded")
	}
	exists, err := LocalBranchExists(context.Background(), repo, "taken")
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("a pre-existing branch was deleted by the failed create")
	}
	if entries, readErr := os.ReadDir(worktreesDir); readErr == nil && len(entries) != 0 {
		t.Fatalf("failed create left worktrees behind: %v", entries)
	}
}

func TestGitCommandErrorTimeoutMessageHidesProgressNoise(t *testing.T) {
	err := &gitCommandError{
		err:     context.DeadlineExceeded,
		stderr:  "Preparing worktree (new branch 'jumpy-lynx')\nUpdating files: 12% (464/3596) Updating files: 13% (468/3596)",
		message: "git worktree add -b jumpy-lynx /tmp/wt timed out after 120s",
	}
	if strings.Contains(err.Error(), "Updating files") {
		t.Fatalf("timeout error leaked git progress output: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout error = %q", err.Error())
	}
}
