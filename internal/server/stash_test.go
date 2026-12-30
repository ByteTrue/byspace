package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

func TestCheckoutStashPopConflictPreservesGitState(t *testing.T) {
	repo := newStashTestRepo(t)
	writeStashTestFile(t, repo, "conflict.txt", "stashed\n")
	writeStashTestFile(t, repo, "added.txt", "stashed untracked\n")
	runGitOut(t, repo, "stash", "push", "-u", "-m", "fixture stash")
	stash := runGitOut(t, repo, "rev-parse", "refs/stash")
	writeStashTestFile(t, repo, "conflict.txt", "current\n")
	runGitOut(t, repo, "commit", "-am", "current")
	head := runGitOut(t, repo, "rev-parse", "HEAD")

	sibling := filepath.Join(t.TempDir(), "sibling")
	runGitOut(t, repo, "worktree", "add", "-b", "sibling", sibling)
	writeStashTestFile(t, sibling, "local.txt", "sibling staged edit\n")
	runGitOut(t, sibling, "add", "local.txt")
	writeStashTestFile(t, sibling, "local.txt", "sibling working edit\n")
	siblingIndex := runGitOut(t, sibling, "ls-files", "--stage")
	siblingStatus := runGitOut(t, sibling, "status", "--porcelain")
	writeStashTestFile(t, repo, "local.txt", "selected working edit\n")

	// Use CLI Git on a disposable twin as the oracle for the failed mutation.
	twin := filepath.Join(t.TempDir(), "twin")
	runGitOut(t, repo, "worktree", "add", "--detach", twin, head)
	writeStashTestFile(t, twin, "local.txt", "selected working edit\n")
	runStashTestConflict(t, twin)
	wantIndex := runGitOut(t, twin, "ls-files", "--stage")
	if !strings.Contains(wantIndex, " 3\tconflict.txt") {
		t.Fatal("fixture did not produce an unmerged index")
	}

	request := newStashTestSession(t)
	response := request("pop", repo, map[string]any{"stashIndex": 0})
	if response["success"] != false || !reflect.DeepEqual(response["error"], map[string]any{
		"code":    "MERGE_CONFLICT",
		"message": "Stash pop conflicted. Git kept the stash. Resolve the conflicts in the checkout before restoring any remaining changes.",
	}) {
		t.Errorf("pop response = %+v", response)
	}
	for _, args := range [][]string{{"ls-files", "--stage"}, {"status", "--porcelain"}, {"rev-parse", "HEAD", "refs/stash"}} {
		if got, want := runGitOut(t, repo, args...), runGitOut(t, twin, args...); got != want {
			t.Errorf("git %v = %q, want %q", args, got, want)
		}
	}
	if got := runGitOut(t, repo, "rev-parse", "refs/stash"); got != stash {
		t.Errorf("stash changed from %s to %s", stash, got)
	}
	for _, name := range []string{"conflict.txt", "added.txt", "local.txt"} {
		if got, want := readStashTestFile(t, repo, name), readStashTestFile(t, twin, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if got := runGitOut(t, sibling, "ls-files", "--stage"); got != siblingIndex {
		t.Errorf("sibling index changed: %q", got)
	}
	if got := runGitOut(t, sibling, "status", "--porcelain"); got != siblingStatus {
		t.Errorf("sibling status changed: %q", got)
	}
	if got := readStashTestFile(t, sibling, "local.txt"); got != "sibling working edit\n" {
		t.Errorf("sibling working edit changed: %q", got)
	}
}

func newStashTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGitOut(t, repo, "init", "-b", "main")
	writeStashTestFile(t, repo, "conflict.txt", "base\n")
	writeStashTestFile(t, repo, "local.txt", "base local\n")
	runGitOut(t, repo, "add", ".")
	runGitOut(t, repo, "commit", "-m", "base")
	return repo
}

func newStashTestSession(t *testing.T) func(string, string, map[string]any) map[string]any {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	session := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", "stash-test")
	return func(op, cwd string, fields map[string]any) map[string]any {
		t.Helper()
		req := map[string]any{"type": "checkout.stash." + op + ".request", "cwd": cwd, "requestId": op}
		for key, value := range fields {
			req[key] = value
		}
		sendSessionFrame(t, ctx, session, req)
		return readUntilSessionType(t, ctx, session, "checkout.stash."+op+".response", "")
	}
}

func writeStashTestFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func readStashTestFile(t *testing.T, dir, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func runStashTestConflict(t *testing.T, dir string) {
	t.Helper()
	cmd := proc.Command("git", "stash", "pop")
	cmd.Dir = dir
	setTestGitIdentity(cmd)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "CONFLICT (content)") {
		t.Fatalf("git stash pop did not conflict: %v\n%s", err, out)
	}
}

func TestCheckoutStashListDistinguishesFailureAndRecovers(t *testing.T) {
	repo := newStashTestRepo(t)
	request := newStashTestSession(t)
	list := func() map[string]any {
		t.Helper()
		return request("list", repo, nil)
	}
	if empty := list(); empty["error"] != nil || !reflect.DeepEqual(empty["entries"], []any{}) {
		t.Fatalf("empty stash list = %+v", empty)
	}

	writeStashTestFile(t, repo, "local.txt", "older edit\n")
	runGitOut(t, repo, "stash", "push", "-m", "older stash")
	writeStashTestFile(t, repo, "local.txt", "newer edit\n")
	runGitOut(t, repo, "stash", "push", "-m", "newer stash")
	before := list()
	want := []any{
		map[string]any{"index": float64(0), "message": "On main: newer stash", "branch": nil, "isBySpace": false},
		map[string]any{"index": float64(1), "message": "On main: older stash", "branch": nil, "isBySpace": false},
	}
	if before["error"] != nil || !reflect.DeepEqual(before["entries"], want) {
		t.Fatalf("healthy stash list = %+v", before)
	}

	saved := readStashTestFile(t, repo, ".git/config")
	writeStashTestFile(t, repo, ".git/config", saved+"\n[invalid fixture config\n")
	failure := list()
	if !reflect.DeepEqual(failure["error"], map[string]any{
		"code":    "UNKNOWN",
		"message": "Could not list stashes. Check the repository's Git configuration and access, then retry.",
	}) || !reflect.DeepEqual(failure["entries"], []any{}) {
		t.Errorf("broken config stash list = %+v", failure)
	}
	writeStashTestFile(t, repo, ".git/config", saved)
	if restored := list(); !reflect.DeepEqual(restored, before) {
		t.Errorf("after repairing config, stash list = %+v, want %+v", restored, before)
	}
}

func TestCheckoutStashPopRefusalAndIndexedRestore(t *testing.T) {
	repo := newStashTestRepo(t)
	request := newStashTestSession(t)
	writeStashTestFile(t, repo, "local.txt", "restore this edit\n")
	saved := request("save", repo, map[string]any{"branch": "main"})
	if saved["success"] != true || saved["error"] != nil {
		t.Fatalf("stash save = %+v", saved)
	}
	writeStashTestFile(t, repo, "conflict.txt", "another stash\n")
	runGitOut(t, repo, "stash", "push", "-m", "manual stash")
	newer := runGitOut(t, repo, "rev-parse", "refs/stash")
	byspace := request("list", repo, map[string]any{"byspaceOnly": true})
	want := []any{
		map[string]any{"index": float64(1), "message": "On main: byspace-auto-stash: main", "branch": "main", "isBySpace": true},
	}
	if byspace["error"] != nil || !reflect.DeepEqual(byspace["entries"], want) {
		t.Fatalf("BySpace stash list = %+v", byspace)
	}

	writeStashTestFile(t, repo, "local.txt", "pre-existing edit\n")
	stashes := runGitOut(t, repo, "stash", "list")
	index := runGitOut(t, repo, "ls-files", "--stage")
	refused := request("pop", repo, map[string]any{"stashIndex": 1})
	if refused["success"] != false || !reflect.DeepEqual(refused["error"], map[string]any{
		"code":    "NOT_ALLOWED",
		"message": "Git refused to pop the stash. Review the existing changes and resolve any outstanding conflicts before retrying.",
	}) {
		t.Errorf("stash pop refusal = %+v", refused)
	}
	if got := runGitOut(t, repo, "stash", "list"); got != stashes {
		t.Errorf("refused pop changed stashes: %q", got)
	}
	if got := runGitOut(t, repo, "ls-files", "--stage"); got != index {
		t.Errorf("refused pop changed index: %q", got)
	}
	if got := readStashTestFile(t, repo, "local.txt"); got != "pre-existing edit\n" {
		t.Errorf("refused pop changed working edit: %q", got)
	}

	writeStashTestFile(t, repo, "local.txt", "base local\n")
	popped := request("pop", repo, map[string]any{"stashIndex": 1})
	if popped["success"] != true || popped["error"] != nil {
		t.Fatalf("indexed stash pop = %+v", popped)
	}
	if got := readStashTestFile(t, repo, "local.txt"); got != "restore this edit\n" {
		t.Errorf("restored working edit = %q", got)
	}
	if got := runGitOut(t, repo, "stash", "list", "--format=%H"); got != newer {
		t.Errorf("remaining stash = %q, want %q", got, newer)
	}
}
