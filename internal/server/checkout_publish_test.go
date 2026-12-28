package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutPushPublishesNewWorktree(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	branch := runGitOut(t, topic, "symbolic-ref", "HEAD")
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, base, "remote", "add", "origin", remote)
	runGitOut(t, base, "config", "push.autoSetupRemote", "false")
	runGitOut(t, base, "branch", "release/next")
	runGitOut(t, base, "push", "origin", "HEAD:refs/heads/main", "refs/heads/release/next")
	runGitOut(t, topic, "tag", strings.TrimPrefix(branch, "refs/heads/"))
	before := runGitOut(t, remote, "show-ref")
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", "publish")
	if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{
		BaseRefName: "release/next",
		BaseRef:     "refs/remotes/origin/release/next",
	}); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, topic, "branch", "--set-upstream-to=origin/release/next")
	runGitOut(t, topic, "config", "push.default", "upstream")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.push.request", "requestId": "legacy", "cwd": topic})
	rejected := readUntilSessionType(t, ctx, ws, "checkout.push.response", "")
	if rejected["success"] != false || !strings.Contains(fmt.Sprint(rejected["error"]), "tracks a base branch") {
		t.Fatalf("legacy topic did not refuse to push to its base: %+v", rejected)
	}
	if got := runGitOut(t, remote, "show-ref"); got != before {
		t.Fatalf("legacy topic mutated the remote: %s", got)
	}
	runGitOut(t, topic, "branch", "--unset-upstream")
	runGitOut(t, topic, "config", "push.default", "simple")

	for _, requestID := range []string{"first", "repeat"} {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.push.request", "requestId": requestID, "cwd": topic})
		result := readUntilSessionType(t, ctx, ws, "checkout.push.response", "")
		if result["success"] != true {
			t.Fatalf("push %s failed: %+v", requestID, result)
		}
		want := runGitOut(t, topic, "rev-parse", "HEAD") + " " + branch
		got := runGitOut(t, remote, "show-ref")
		if got != want+"\n"+before {
			t.Fatalf("unexpected remote refs:\n%s\nwant topic %s and existing refs:\n%s", got, want, before)
		}
		if got := runGitOut(t, topic, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/origin/"+strings.TrimPrefix(branch, "refs/heads/") {
			t.Fatalf("unexpected upstream %s", got)
		}
	}
}

func TestCheckoutCreatePRPublishesToRecordedBase(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	repo := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	bare := t.TempDir()
	runGitOut(t, bare, "init", "--bare", "-b", "main")
	const origin = "https://github.com/byspace-test/fixture.git"
	runGitOut(t, repo, "remote", "add", "origin", origin)
	runGitOut(t, repo, "config", "url."+filepath.ToSlash(bare)+".insteadOf", origin)
	runGitOut(t, repo, "branch", "release/next")
	runGitOut(t, repo, "push", "origin", "HEAD:refs/heads/main", "refs/heads/release/next")
	if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{BaseRefName: "release/next", BaseRef: "refs/remotes/origin/release/next"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_TEST_BARE_REMOTE", bare)
	calls := stubPublishForge(t)
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", "pr-publish")
	create := func(id, baseRef string) map[string]any {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.pr.create.request", "requestId": id, "cwd": topic, "baseRef": baseRef})
		return readUntilSessionType(t, ctx, ws, "checkout.pr.create.response", "")
	}

	if rejected := create("stale base", "main"); rejected["error"] == nil || rejected["url"] != nil {
		t.Fatalf("stale PR base reported success: %+v", rejected)
	}
	if got := runGitOut(t, bare, "for-each-ref", "refs/heads/feature/x"); got != "" {
		t.Fatalf("stale PR base published a branch: %s", got)
	}

	t.Setenv("BYSPACE_TEST_FORGE_DEFAULT", "byspace-test/fork")
	if rejected := create("other forge", "origin/release/next"); rejected["error"] == nil || rejected["url"] != nil {
		t.Fatalf("different forge reported success: %+v", rejected)
	}
	if got := runGitOut(t, bare, "for-each-ref", "refs/heads/feature/x"); got != "" {
		t.Fatalf("wrong forge published a branch: %s", got)
	}
	t.Setenv("BYSPACE_TEST_FORGE_DEFAULT", "")

	// A diverged remote topic must fail before any forge write.
	runGitOut(t, repo, "config", "user.email", testGitAuthorEmail)
	runGitOut(t, repo, "config", "user.name", testGitAuthorName)
	runGitOut(t, repo, "commit", "--allow-empty", "-m", "remote-only commit")
	runGitOut(t, repo, "push", "origin", "HEAD:refs/heads/feature/x")
	if rejected := create("rejected", "origin/release/next"); rejected["error"] == nil || rejected["url"] != nil {
		t.Fatalf("rejected push reported success: %+v", rejected)
	}
	if raw, err := os.ReadFile(calls); err == nil || !os.IsNotExist(err) {
		t.Fatalf("forge called after rejected push: %q (%v)", raw, err)
	}
	// Bring the fixture branch up to date without rewriting either side.
	runGitOut(t, topic, "merge", "--ff-only", "refs/remotes/origin/feature/x")
	if created := create("created", "origin/release/next"); created["error"] != nil || created["url"] != "https://github.com/byspace-test/fixture/pull/42" {
		t.Fatalf("PR creation failed: %+v", created)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	want := "--repo\ngithub.com/byspace-test/fixture\n--head\nfeature/x"
	if !strings.Contains(string(raw), want) || !strings.Contains(string(raw), "--base\nrelease/next") || !strings.Contains(string(raw), "--title\nremote-only commit") {
		t.Fatalf("wrong PR repository, head or base: %q", raw)
	}
	if got := runGitOut(t, topic, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/origin/feature/x" {
		t.Fatalf("unexpected upstream %s", got)
	}
}

func stubPublishForge(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	path := filepath.Join(bin, "calls.txt")
	t.Setenv("BYSPACE_TEST_FORGE_CALLS", path)
	src := filepath.Join(bin, "main.go")
	const fake = `package main
import ("fmt"; "os"; "os/exec"; "strings")
func main() {
 if len(os.Args)>3 && os.Args[1]=="repo" && os.Args[2]=="set-default" && os.Args[3]=="--view" {
  fmt.Println(os.Getenv("BYSPACE_TEST_FORGE_DEFAULT"))
  return
 }
 if len(os.Args)>1 && os.Args[1]=="api" {
  out, err:=exec.Command("git","--git-dir",os.Getenv("BYSPACE_TEST_BARE_REMOTE"),"rev-parse","refs/heads/feature/x").Output()
  if err!=nil { os.Exit(1) }
  fmt.Print(string(out))
  return
 }
 if len(os.Args)<3 || os.Args[1]!="pr" || os.Args[2]!="create" { os.Exit(1) }
 if err:=os.WriteFile(os.Getenv("BYSPACE_TEST_FORGE_CALLS"),[]byte(strings.Join(os.Args[1:], "\n")),0600); err!=nil { panic(err) }
 fmt.Println("https://github.com/byspace-test/fixture/pull/42")
}`
	if err := os.WriteFile(src, []byte(fake), 0600); err != nil {
		t.Fatal(err)
	}
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, name), src).CombinedOutput(); err != nil {
		t.Fatalf("build fake forge: %v: %s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return path
}
