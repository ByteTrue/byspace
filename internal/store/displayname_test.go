package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

// A Git workspace shows its branch, a detached HEAD shows its short commit SHA, and a plain
// non-Git directory falls back to the directory name.
func TestDeriveWorkspaceDisplayName(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "my-project")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		cmd := proc.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "feature-x")
	run("config", "user.email", "a@b")
	run("config", "user.name", "a")
	run("add", "f")
	run("commit", "-qm", "init")
	shortSHA := run("rev-parse", "--short", "HEAD")

	if got := DeriveWorkspaceDisplayName(repo); got != "feature-x" {
		t.Fatalf("branch should win: %q", got)
	}

	// Detached HEAD: derive from the short commit SHA, not "HEAD" or directory name.
	run("checkout", "-q", "--detach")
	if got := DeriveWorkspaceDisplayName(repo); got != shortSHA {
		t.Fatalf("detached HEAD should resolve to short SHA %q, got %q", shortSHA, got)
	}
}

func TestDeriveWorkspaceDisplayNameNonGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plain-dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := DeriveWorkspaceDisplayName(dir); got != "plain-dir" {
		t.Fatalf("got %q", got)
	}
}
