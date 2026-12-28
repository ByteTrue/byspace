package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanWorktreeWindowsHeldFile(t *testing.T) {
	repo, linked := testLinkedWorktree(t)
	path := filepath.Join(linked, "held.txt")
	if err := os.WriteFile(path, []byte("in use"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, linked, "add", "held.txt")
	runGitTest(t, linked, "commit", "-qm", "track held file")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := RemoveCleanWorktree(t.Context(), repo, linked, func() error { return nil }); err == nil {
		t.Fatal("reported a held file as removed")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "in use" {
		t.Fatalf("lost held file: %q, %v", got, err)
	}
	assertFeatureRegistration(t, repo, false)
}

func TestCleanWorktreeRetriesEmptyWindowsDirectory(t *testing.T) {
	path := t.TempDir()
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	checks := 0
	err = RemoveCleanWorktree(t.Context(), "", path, func() error {
		checks++
		// Release only after the first rmdir failed with the handle open.
		if checks == 3 {
			return held.Close()
		}
		return nil
	})
	if err != nil || !pathAbsent(path) || checks < 3 {
		t.Fatalf("empty directory after %d checks: %v", checks, err)
	}
}
