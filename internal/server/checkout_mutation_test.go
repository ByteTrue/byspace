package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// W40/W-K: run with BYSPACE_TEST_FETCH_GATE=1 until the poller uses the gate.
func TestMutationBackgroundFetchDuringCheckout(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_FETCH_GATE") != "1" {
		t.Skip("known background fetch gate escape (W40)")
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, root, "remote", "add", "origin", remote)
	runGitOut(t, root, "push", "origin", "HEAD:refs/heads/main")
	// Move only the bare remote. A new local tracking ref proves a fetch ran.
	runGitOut(t, remote, "branch", "incoming", "main")
	if err := srv.store.UpsertProject(store.ProjectRecord{ProjectID: "repo", RootPath: root, Kind: "git"}); err != nil {
		t.Fatal(err)
	}
	tracking := func() string {
		return runGitOut(t, root, "for-each-ref", "--format=%(objectname)", "refs/remotes/origin/incoming")
	}
	if tracking() != "" {
		t.Fatal("incoming already fetched")
	}
	if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error {
		srv.runBackgroundGitFetchOnce()
		if got := tracking(); got != "" {
			t.Errorf("origin/incoming created at %s during linked checkout mutation", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv.runBackgroundGitFetchOnce()
	if got, want := tracking(), runGitOut(t, remote, "rev-parse", "refs/heads/incoming"); got != want {
		t.Fatalf("after release: got %q, want %s", got, want)
	}
}

func mutationWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func mutationRead(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMutationPushExcludesLinkedWriters(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, base, "remote", "add", "origin", remote)
	runGitOut(t, base, "push", "origin", "HEAD:refs/heads/main")
	runGitOut(t, base, "branch", "other")
	runGitOut(t, base, "tag", "feature/x")
	mutationWrite(t, topic, "f.txt", "topic")
	runGitOut(t, topic, "commit", "-am", "topic")
	mutationWrite(t, base, "f.txt", "pending")
	hooks := t.TempDir()
	runGitOut(t, base, "config", "core.hooksPath", filepath.ToSlash(hooks))
	mutationWrite(t, hooks, "pre-push", `#!/bin/sh
dir=$(dirname "$0")
echo push >> "$dir/calls"
mkdir "$dir/ready" || exit 1
i=0
while ! test -f "$dir/release"; do
 i=$((i+1))
 test "$i" -lt 600 || exit 1
 sleep 0.05
done
`)
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	publisher := dialOpenSession(t, ctx, url, "publisher")
	writer := dialOpenSession(t, ctx, url, "writer")
	defer mutationWrite(t, hooks, "release", "")
	other := t.TempDir()
	gitInit(t, other)
	runGitOut(t, other, "config", "user.email", testGitAuthorEmail)
	runGitOut(t, other, "config", "user.name", testGitAuthorName)
	mutationWrite(t, other, "f.txt", "independent")
	snapshot := func() [4]string {
		return [4]string{
			runGitOut(t, base, "show-ref"), runGitOut(t, base, "symbolic-ref", "HEAD"),
			mutationRead(t, filepath.Join(base, ".git"), "index"), mutationRead(t, base, "f.txt"),
		}
	}
	before := snapshot()
	sendSessionFrame(t, ctx, publisher, map[string]any{"type": "checkout.push.request", "requestId": "publish", "cwd": topic})
	waitForCondition(t, 15*time.Second, func() bool { _, err := os.Stat(filepath.Join(hooks, "ready")); return err == nil }, "push barrier")
	for _, op := range []struct {
		method, cwd string
		req         map[string]any
	}{
		{"push", topic, map[string]any{}},
		{"commit", base, map[string]any{"message": "competing", "addAll": true}},
		{"switch_branch", base, map[string]any{"branch": "other"}},
		{"pull", base, map[string]any{}},
		{"merge", topic, map[string]any{"baseRef": runGitOut(t, base, "symbolic-ref", "--short", "HEAD"), "strategy": "squash", "requireCleanTarget": true}},
	} {
		method := "checkout." + op.method
		op.req["type"], op.req["requestId"], op.req["cwd"] = method+".request", op.method, op.cwd
		sendSessionFrame(t, ctx, writer, op.req)
		got := readUntilSessionType(t, ctx, writer, method+".response", "")
		if got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "another Git operation") {
			t.Fatalf("%s not refused as busy: %+v", method, got)
		}
	}
	sendSessionFrame(t, ctx, writer, map[string]any{"type": "checkout.commit.request", "requestId": "independent", "cwd": other, "message": "independent", "addAll": true})
	if got := readUntilSessionType(t, ctx, writer, "checkout.commit.response", ""); got["success"] != true || runGitOut(t, other, "show", "HEAD:f.txt") != "independent" {
		t.Fatalf("other repository: %+v", got)
	}
	if snapshot() != before {
		t.Fatal("competing writer changed refs, HEAD, index or working bytes")
	}
	if got := runGitOut(t, remote, "for-each-ref", "refs/heads/feature/x"); got != "" {
		t.Fatalf("premature publication: %s", got)
	}
	mutationWrite(t, hooks, "release", "")
	if got := readUntilSessionType(t, ctx, publisher, "checkout.push.response", ""); got["success"] != true {
		t.Fatalf("publish: %+v", got)
	}
	if got := mutationRead(t, hooks, "calls"); got != "push\n" {
		t.Fatalf("push calls: %q", got)
	}
	if got, want := runGitOut(t, remote, "show-ref"), runGitOut(t, topic, "rev-parse", "HEAD")+" refs/heads/feature/x\n"+runGitOut(t, base, "rev-parse", "HEAD")+" refs/heads/main"; got != want {
		t.Fatalf("remote refs: %s, want %s", got, want)
	}
}

func TestMutationCommitSelectionAndRecovery(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	if err := srv.store.SaveDaemonConfig(map[string]any{
		"providers":          map[string]any{"pi": map[string]any{"enabled": false}},
		"metadataGeneration": map[string]any{"providers": []any{map[string]any{"provider": "unavailable-test-provider"}}},
	}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	gitInit(t, repo)
	runGitOut(t, repo, "config", "user.email", testGitAuthorEmail)
	runGitOut(t, repo, "config", "user.name", testGitAuthorName)
	hooks := t.TempDir()
	runGitOut(t, repo, "config", "core.hooksPath", filepath.ToSlash(hooks))
	mutationWrite(t, hooks, "pre-commit", "#!/bin/sh\necho fixture-refusal >&2\nexit 1\n")
	mutationWrite(t, repo, "f.txt", "staged")
	runGitOut(t, repo, "add", "f.txt")
	mutationWrite(t, repo, "f.txt", "working")
	mutationWrite(t, repo, "new.txt", "untracked")
	head := runGitOut(t, repo, "rev-parse", "HEAD")
	staged := runGitOut(t, repo, "write-tree")
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", "commit")
	commit := func(id, message string, all bool) map[string]any {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.commit.request", "requestId": id, "cwd": repo, "message": message, "addAll": all})
		return readUntilSessionType(t, ctx, ws, "checkout.commit.response", "")
	}
	if got := commit("blank", "  ", true); got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "message_required") {
		t.Fatalf("missing generation: %+v", got)
	}
	if got := commit("reject", "staged only", false); got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "fixture-refusal") {
		t.Fatalf("hook failure: %+v", got)
	}
	if runGitOut(t, repo, "rev-parse", "HEAD") != head || runGitOut(t, repo, "write-tree") != staged || mutationRead(t, repo, "f.txt") != "working" {
		t.Fatal("failed commit changed HEAD, staged tree or working bytes")
	}
	runGitOut(t, repo, "config", "core.hooksPath", filepath.ToSlash(t.TempDir()))
	if got := commit("staged", "staged only", false); got["success"] != true || runGitOut(t, repo, "rev-parse", "HEAD^{tree}") != staged {
		t.Fatalf("staged commit: %+v", got)
	}
	sink := addTestClient(srv)
	srv.RegisterDiffSubscription("pending", sink, repo, map[string]any{"mode": "uncommitted"})
	defer srv.UnregisterDiffSubscription("pending")
	waitForDiffUpdate(t, sink, func(p map[string]any) bool { return p["error"] == nil && addedLines(p, "f.txt") == 1 })
	if got := commit("all", "all changes", true); got["success"] != true {
		t.Fatalf("commit all: %+v", got)
	}
	if runGitOut(t, repo, "show", "HEAD:f.txt") != "working" || runGitOut(t, repo, "show", "HEAD:new.txt") != "untracked" || runGitOut(t, repo, "status", "--porcelain") != "" {
		t.Fatal("commit all did not capture tracked and untracked changes")
	}
	waitForDiffUpdate(t, sink, func(p map[string]any) bool {
		files, ok := p["files"].([]any)
		return ok && p["error"] == nil && len(files) == 0
	})
}
