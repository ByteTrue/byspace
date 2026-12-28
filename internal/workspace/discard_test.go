package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestDiscardPathsProtectsIndexAndLinkedParent(t *testing.T) {
	testutil.IsolateFileGit(t)
	root := t.TempDir()
	runGitTest(t, root, "init", "-b", "main")
	mergeGateWrite(t, root, "src/file", "old")
	runGitTest(t, root, "add", "src/file")
	runGitTest(t, root, "commit", "-qm", "base")
	runGitTest(t, root, "rm", "src/file")
	mergeGateWrite(t, root, "other/file", "sentinel")
	linkWorkspaceDir(t, root, "other", "src")

	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read(".git/index")
	ref := mergeGateHead(t, root)
	for _, paths := range [][]string{nil, {}, {"src/file"}, {"src"}} {
		if err := DiscardPaths(t.Context(), root, paths); err == nil {
			t.Fatalf("accepted %q", paths)
		}
		if read(".git/index") != before || read("other/file") != "sentinel" || mergeGateHead(t, root) != ref {
			t.Fatalf("mutation after refusing %q", paths)
		}
	}
}

func TestDiscardPathsKeepsIgnoredBytesWhenRestoringIgnoreRules(t *testing.T) {
	testutil.IsolateFileGit(t)
	root := t.TempDir()
	runGitTest(t, root, "init", "-b", "main")
	mergeGateWrite(t, root, "folder/.gitignore", "junk\n")
	runGitTest(t, root, "add", "folder/.gitignore")
	runGitTest(t, root, "commit", "-qm", "base")
	mergeGateWrite(t, root, "folder/.gitignore", "private\n")
	mergeGateWrite(t, root, "folder/sub/private", "ignored sentinel")
	mergeGateWrite(t, root, "folder/sub/junk", "discard")
	if err := DiscardPaths(t.Context(), root, []string{"folder"}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "folder", ".gitignore")); err != nil || string(data) != "junk\n" {
		t.Fatalf("ignore rules: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "folder", "sub", "private")); err != nil || string(data) != "ignored sentinel" {
		t.Fatalf("ignored file: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "folder", "sub", "junk")); !os.IsNotExist(err) {
		t.Fatalf("untracked file remains: %v", err)
	}
}

func TestDiscardPathsRejectsObstructedConflict(t *testing.T) {
	testutil.IsolateFileGit(t)
	f := newMergeGateFixture(t)
	f.commit(t, f.target, "shared.txt", "main\n", "main")
	f.commit(t, f.source, "shared.txt", "feature\n", "feature")
	if _, err := Git(t.Context(), f.target, "merge", "feature"); err == nil || mergeGateGit(t, f.target, "ls-files", "-u") == "" {
		t.Fatal("expected an unmerged index")
	}
	if err := os.Remove(filepath.Join(f.target, "shared.txt")); err != nil {
		t.Fatal(err)
	}
	mergeGateWrite(t, f.target, "shared.txt/notes", "sentinel")
	index := filepath.Join(f.target, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := DiscardPaths(t.Context(), f.target, []string{"shared.txt"}); err == nil {
		t.Error("accepted obstructed conflict")
	}
	if after, err := os.ReadFile(index); err != nil || string(after) != string(before) {
		t.Errorf("conflict index changed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(f.target, "shared.txt", "notes")); err != nil || string(data) != "sentinel" {
		t.Fatalf("notes: %q %v", data, err)
	}
}
