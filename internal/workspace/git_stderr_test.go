package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func runGitSetup(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := proc.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestRunGitCapturesStderrAndPreservesUnwrap(t *testing.T) {
	repo := t.TempDir()
	runGitSetup(t, repo, "init", "-b", "main")
	runGitSetup(t, repo, "config", "user.email", "test@example.com")
	runGitSetup(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, repo, "add", "README.md")
	runGitSetup(t, repo, "commit", "-m", "init")

	err := SwitchBranch(context.Background(), repo, "missing-branch", false, "", nil)
	if err == nil {
		t.Fatal("expected error switching to missing branch")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "missing-branch") {
		t.Fatalf("SwitchBranch() error = %q, want git stderr mentioning missing-branch", err.Error())
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected wrapped *exec.ExitError, got %T", err)
	}

	worktreeDir := filepath.Join(t.TempDir(), "wt")
	_, wtErr := runGit(context.Background(), repo, "worktree", "add", worktreeDir, "main")
	if wtErr == nil {
		t.Fatal("expected error checking out main into second worktree")
	}
	code, msg := ToWorktreeWireError(wtErr)
	if code != WorktreeErrBranchAlreadyCheckedOut {
		t.Fatalf("ToWorktreeWireError() code = %q, want %q (msg=%q)", code, WorktreeErrBranchAlreadyCheckedOut, msg)
	}
}
