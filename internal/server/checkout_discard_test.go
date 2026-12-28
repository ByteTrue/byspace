package server

import (
	"context"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/coder/websocket"
)

func discardRequest(t *testing.T, ctx context.Context, ws *websocket.Conn, cwd string, paths any) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.discard_changes.request", "requestId": "discard", "cwd": cwd, "paths": paths})
	return readUntilSessionType(t, ctx, ws, "checkout.discard_changes.response", "")
}

// Include ignored and untracked files, which a clean Git status cannot account for.
func discardSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{".git/index": mutationRead(t, root, ".git/index"), ".git/HEAD": mutationRead(t, root, ".git/HEAD"), ".git/refs": runGitOut(t, root, "show-ref")}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			result[path] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDiscardRefusesUnsafeSelection(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv := newWorktreeArchiveTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	for _, tc := range []struct {
		name  string
		paths any
	}{
		{"empty", []string{}},
		{"null", nil},
		{"blank", []string{"f.txt", " "}},
		{"null item", []any{"f.txt", nil}},
		{"nul byte", []string{"f.txt", "x\x00"}},
		{"metadata", []string{"f.txt", ".git/index"}},
		{"absolute", []string{"f.txt", "/top"}},
		{"backslash traversal", []string{"f.txt", "..\\outside"}},
		{"wrong type", "f.txt"},
		{"partial", []any{"f.txt", 42}},
		{"whole tree", []string{"."}},
		{"unclean", []string{"f.txt", "folder/../sentinel"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			gitInit(t, repo)
			writeRepoFile(t, repo, "f.txt", "selected staged")
			gitIn(t, repo, "add", "f.txt")
			writeRepoFile(t, repo, "f.txt", "work\x00bytes")
			writeRepoFile(t, repo, "sentinel", "untracked")
			writeRepoFile(t, repo, ".gitignore", "private\n")
			writeRepoFile(t, repo, "private", "ignored")
			before := discardSnapshot(t, repo)
			got := discardRequest(t, ctx, ws, repo, tc.paths)
			failure, _ := got["error"].(map[string]any)
			message, _ := failure["message"].(string)
			invalid := strings.Contains(message, "invalid discard path") || strings.Contains(message, "discard requires")
			if got["success"] != false || !invalid {
				t.Errorf("expected input refusal: %+v", got)
			}
			if !reflect.DeepEqual(before, discardSnapshot(t, repo)) {
				t.Error("refusal changed index, refs or files")
			}
		})
	}
}

func TestDiscardChecksEveryObstructionBeforeReset(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv := newWorktreeArchiveTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	for _, tc := range []struct{ name, blocker, selection string }{
		{"directory", "src/old/notes", "src/old"},
		{"unstaged", "src", "src/old"},
		{"parent", "src", "src/old"},
		{"replacement", "src/old", "src/old"},
		{"inside selected folder", "src/old/notes", "src"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			gitInit(t, repo)
			writeRepoFile(t, repo, "src/old", "original")
			gitIn(t, repo, "add", "src/old")
			gitIn(t, repo, "commit", "-qm", "original")
			gitIn(t, repo, "rm", "src/old")
			if tc.name == "unstaged" {
				gitIn(t, repo, "reset", "-q", "HEAD", "--", "src/old")
			}
			writeRepoFile(t, repo, tc.blocker, "unsaved\x00bytes")
			writeRepoFile(t, repo, "f.txt", "staged")
			gitIn(t, repo, "add", "f.txt")
			writeRepoFile(t, repo, "keep", "unrelated")
			before := discardSnapshot(t, repo)
			got := discardRequest(t, ctx, ws, repo, []string{"f.txt", tc.selection})
			failure, _ := got["error"].(map[string]any)
			message, _ := failure["message"].(string)
			if got["success"] != false || !strings.Contains(message, "before restoring \"src/old\"") {
				t.Errorf("expected obstruction refusal: %+v", got)
			}
			if !reflect.DeepEqual(before, discardSnapshot(t, repo)) {
				t.Error("obstruction changed index, refs or files")
			}
		})
	}
}

func TestDiscardRootRelativeSelection(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitInit(t, repo)
	for _, name := range []string{"[ab].txt", "a.txt", " leading", "nested/[ab].txt", "folder/tracked", "removed"} {
		writeRepoFile(t, repo, name, "original")
	}
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-qm", "files")
	refs := runGitOut(t, repo, "show-ref")
	gitIn(t, repo, "mv", "f.txt", "new.txt")
	gitIn(t, repo, "rm", "removed")
	for _, name := range []string{"[ab].txt", "a.txt", " leading", "nested/[ab].txt", "folder/tracked", "folder/junk", "folder/private", "folder2/keep", "added", "keep", "junk/[ab]", "junk/a", "scratch/untracked"} {
		writeRepoFile(t, repo, name, "changed\x00"+name)
	}
	writeRepoFile(t, repo, ".gitignore", "private\n")
	gitIn(t, repo, "add", "added", "a.txt")
	srv := newWorktreeArchiveTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	paths := []string{"new.txt", "f.txt", "[ab].txt", " leading", "folder", "added", "removed", "junk/[ab]", "scratch"}
	got := discardRequest(t, ctx, ws, filepath.Join(repo, "nested"), paths)
	if got["success"] != true {
		t.Fatalf("discard: %+v", got)
	}
	if runGitOut(t, repo, "show-ref") != refs || runGitOut(t, repo, "diff", "--cached", "--name-only") != "a.txt" {
		t.Fatal("unexpected refs or staged paths")
	}
	for _, name := range []string{"[ab].txt", " leading", "folder/tracked", "removed"} {
		if got := mutationRead(t, repo, name); got != "original" {
			t.Errorf("%q = %q", name, got)
		}
	}
	if mutationRead(t, repo, "f.txt") != "x" {
		t.Error("rename source not restored")
	}
	for _, name := range []string{"new.txt", "added", "folder/junk", "junk/[ab]", "scratch"} {
		if _, err := os.Lstat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Errorf("%q should be gone: %v", name, err)
		}
	}
	for _, name := range []string{"a.txt", "nested/[ab].txt", "folder/private", "folder2/keep", "keep", "junk/a"} {
		if got := mutationRead(t, repo, name); got != "changed\x00"+name {
			t.Errorf("%q changed to %q", name, got)
		}
	}
}

func TestDiscardBeforeFirstCommit(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q", "-b", "main")
	writeRepoFile(t, repo, "new", "selected")
	writeRepoFile(t, repo, "keep", "unrelated")
	gitIn(t, repo, "add", "new", "keep")
	srv := newWorktreeArchiveTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	got := discardRequest(t, ctx, dialDiffSession(t, ctx, srv), repo, []string{"new"})
	if got["success"] != true {
		t.Fatalf("unborn discard: %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(repo, "new")); !os.IsNotExist(err) {
		t.Errorf("selected file remains: %v", err)
	}
	kept := runGitOut(t, repo, "ls-files") == "keep" && mutationRead(t, repo, "keep") == "unrelated"
	if !kept || runGitOut(t, repo, "for-each-ref") != "" {
		t.Fatal("unexpected unborn index, refs or sibling")
	}
}

func TestDiscardNestedScopeCannotReachSibling(t *testing.T) {
	testutil.IsolateFileGit(t)
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "f.txt", "outside")
	writeRepoFile(t, repo, "nested/selected", "inside")
	gitIn(t, repo, "add", "-A")
	nested := filepath.Join(repo, "nested")
	srv := newWorktreeArchiveTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	owner := dialDiffSession(t, ctx, srv)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	scoped := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "scoped-discard")
	fixture := sessionScopeFixture{ctx: ctx, ownerWS: owner}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "set-scope", "sessionId": fixture.sessionIDForOtherConnection(t),
		"scope": map[string]any{"pathPrefixes": []string{nested}},
	})
	if got := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", ""); got["updated"] != true {
		t.Fatalf("scope: %+v", got)
	}
	before := discardSnapshot(t, repo)
	got := discardRequest(t, ctx, scoped, nested, []string{"nested/selected", "f.txt"})
	if got["success"] != false || !reflect.DeepEqual(before, discardSnapshot(t, repo)) {
		t.Fatalf("out-of-scope discard: %+v", got)
	}
	got = discardRequest(t, ctx, scoped, nested, []string{"nested/selected"})
	_, err := os.Stat(filepath.Join(nested, "selected"))
	discarded := got["success"] == true && os.IsNotExist(err)
	if !discarded || mutationRead(t, repo, "f.txt") != "outside" {
		t.Fatalf("in-scope discard: %+v", got)
	}
}
