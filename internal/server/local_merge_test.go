package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestLocalMergeDirection(t *testing.T) {
	for _, tc := range []struct {
		name, method, restriction, refusal string
	}{
		{"into base", "checkout.merge", "", ""},
		{"from base", "checkout.merge_from_base", "", ""},
		{"dirty base", "checkout.merge", "dirty", "target has uncommitted changes"},
		{"dirty topic", "checkout.merge_from_base", "dirty", "target has uncommitted changes"},
		{"locked base", "checkout.merge", "locked", "(locked)"},
		{"conflict", "checkout.merge", "conflict", "merge conflict"},
		{"self merge", "checkout.merge", "self", "cannot merge a branch into itself"},
		{"origin tracking base", "checkout.merge", "origin", ""},
		{"local base tracks another branch", "checkout.merge", "other-upstream", "local base tracks a different branch"},
		{"base not checked out", "checkout.merge", "unchecked", "check out unchecked in a worktree"},
		{"operation in progress", "checkout.merge", "busy", "(MERGE_HEAD)"},
		{"target outside scope", "checkout.merge", "scope", "merge target is outside the session scope"},
		{"ignored target file", "checkout.merge", "ignored", "merge would overwrite untracked path"},
		{"squash into base", "checkout.merge", "squash", ""},
		{"stale default base", "checkout.merge", "stale-default", "worktree base is refs/heads/release/next"},
		{"recorded non-default base", "checkout.merge", "recorded-base", ""},
		{"already contained", "checkout.merge", "contained", "nothing to merge in this direction"},
		{"existing branch metadata", "checkout.merge", "existing", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newWorktreeArchiveTestServer(t)
			topic := createTestWorktree(t, srv)
			base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
			runGitOut(t, base, "config", "user.email", testGitAuthorEmail)
			runGitOut(t, base, "config", "user.name", testGitAuthorName)
			baseBranch := runGitOut(t, base, "symbolic-ref", "--short", "HEAD")
			target := base
			if tc.method == "checkout.merge_from_base" {
				target = topic
			}
			commit := func(dir, name, contents string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
				runGitOut(t, dir, "add", "--", name)
				runGitOut(t, dir, "commit", "-m", contents)
			}
			commit(topic, "topic.txt", "topic")
			if tc.restriction == "conflict" {
				commit(base, "topic.txt", "conflict")
			} else if target == topic {
				commit(base, "base.txt", "base")
			}
			switch tc.restriction {
			case "dirty":
				if err := os.WriteFile(filepath.Join(target, "f.txt"), []byte("local edit"), 0600); err != nil {
					t.Fatal(err)
				}
			case "locked":
				// Main checkouts cannot be locked, so use a linked base.
				linked := filepath.Join(t.TempDir(), "locked")
				runGitOut(t, base, "worktree", "add", "-b", "locked-base", linked)
				runGitOut(t, base, "worktree", "lock", linked)
				base, baseBranch, target = linked, "locked-base", linked
			case "self":
				baseBranch = "feature/x"
			case "origin", "other-upstream":
				runGitOut(t, base, "remote", "add", "origin", t.TempDir())
				runGitOut(t, base, "update-ref", "refs/remotes/origin/"+baseBranch, "HEAD")
				tracked := baseBranch
				if tc.restriction == "other-upstream" {
					tracked = "different"
					runGitOut(t, base, "update-ref", "refs/remotes/origin/"+tracked, "HEAD")
				}
				runGitOut(t, base, "branch", "--set-upstream-to=origin/"+tracked, baseBranch)
				baseBranch = "origin/" + baseBranch
			case "unchecked":
				runGitOut(t, base, "branch", "unchecked")
				baseBranch = "unchecked"
			case "ignored":
				commit(base, "base.txt", "base")
				for name, contents := range map[string]string{filepath.Join(base, ".git", "info", "exclude"): "/topic.txt\n", filepath.Join(base, "topic.txt"): "local only"} {
					if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
						t.Fatal(err)
					}
				}
			case "existing":
				if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{BaseRefName: "feature/x"}); err != nil {
					t.Fatal(err)
				}
				baseBranch = workspace.ResolveDiffBaseRef(t.Context(), topic)
			case "contained":
				runGitOut(t, base, "merge", "--ff-only", "refs/heads/feature/x")
			case "recorded-base", "stale-default":
				linked := filepath.Join(t.TempDir(), "release")
				runGitOut(t, base, "worktree", "add", "-b", "release/next", linked)
				if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{BaseRefName: "release/next", BaseRef: "refs/heads/release/next"}); err != nil {
					t.Fatal(err)
				}
				if tc.restriction == "recorded-base" {
					base, target, baseBranch = linked, linked, workspace.ResolveDiffBaseRef(t.Context(), topic)
				}
			case "busy":
				if err := os.WriteFile(filepath.Join(base, ".git", "MERGE_HEAD"), []byte(runGitOut(t, topic, "rev-parse", "HEAD")+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			baseBefore := runGitOut(t, base, "rev-parse", "HEAD")
			topicBefore := runGitOut(t, topic, "rev-parse", "HEAD")
			beforeStatus := runGitOut(t, target, "status", "--porcelain")
			httpServer := httptest.NewServer(srv)
			t.Cleanup(httpServer.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			t.Cleanup(cancel)
			wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
			conn := dialOpenSession(t, ctx, wsURL, "local-merge")
			if tc.restriction == "scope" {
				scoped := dialOpenSession(t, ctx, wsURL, "local-merge-scoped")
				fixture := sessionScopeFixture{ctx: ctx, ownerWS: conn}
				sendSessionFrame(t, ctx, conn, map[string]any{
					"type": "access.session.set_scope.request", "requestId": "set-scope", "sessionId": fixture.sessionIDForOtherConnection(t),
					"scope": map[string]any{"pathPrefixes": []string{topic}},
				})
				if got := readUntilSessionType(t, ctx, conn, "access.session.set_scope.response", ""); got["updated"] != true {
					t.Fatalf("scope: %+v", got)
				}
				conn = scoped
			}
			req := map[string]any{"type": tc.method + ".request", "requestId": "merge", "cwd": topic, "baseRef": baseBranch, "requireCleanTarget": true}
			if tc.restriction == "squash" {
				req["strategy"] = "squash"
			}
			sendSessionFrame(t, ctx, conn, req)
			result := readUntilSessionType(t, ctx, conn, tc.method+".response", "")
			wantSuccess := tc.refusal == ""
			if result["success"] != wantSuccess {
				t.Fatalf("merge response: %+v", result)
			}
			baseAfter := runGitOut(t, base, "rev-parse", "HEAD")
			topicAfter := runGitOut(t, topic, "rev-parse", "HEAD")
			if tc.restriction == "ignored" {
				contents, err := os.ReadFile(filepath.Join(base, "topic.txt"))
				if err != nil {
					t.Fatal(err)
				}
				if string(contents) != "local only" {
					t.Fatal("ignored file changed")
				}
			}
			if !wantSuccess {
				failure, _ := result["error"].(map[string]any)
				message, _ := failure["message"].(string)
				if !strings.Contains(message, tc.refusal) {
					t.Fatalf("want refusal containing %q, got %+v", tc.refusal, result)
				}
				if got := runGitOut(t, target, "status", "--porcelain"); got != beforeStatus {
					t.Fatalf("checkout changed after refusal: %s", got)
				}
				if baseAfter != baseBefore {
					t.Fatal("base changed after refusal")
				}
				if topicAfter != topicBefore {
					t.Fatal("topic changed after refusal")
				}
				return
			}
			if tc.restriction == "squash" {
				if got := runGitOut(t, base, "rev-parse", "HEAD^"); got != baseBefore {
					t.Fatalf("squash parent: %s", got)
				}
				if got := runGitOut(t, base, "show", "HEAD:topic.txt"); got != "topic" {
					t.Fatalf("squashed content: %s", got)
				}
				if topicAfter != topicBefore {
					t.Fatal("topic changed during squash")
				}
				return
			}
			if target == base {
				if baseAfter != topicBefore {
					t.Fatalf("base did not advance to topic: %s", baseAfter)
				}
				if topicAfter != topicBefore {
					t.Fatal("topic changed during merge into base")
				}
			} else {
				if baseAfter != baseBefore {
					t.Fatal("base changed during update")
				}
				runGitOut(t, topic, "merge-base", "--is-ancestor", baseBefore, topicAfter)
				runGitOut(t, topic, "merge-base", "--is-ancestor", topicBefore, topicAfter)
			}
		})
	}
}

// Stop Git after squash has populated the index, before BySpace can commit it.
// A second connection must not take that index, even from another working directory.
func TestLocalMergeSquashExcludesConcurrentCommit(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	// A competing Commit from the UI omits the message. Never launch a
	// provider in this fixture, even if the busy check regresses.
	if err := srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"pi": map[string]any{"enabled": false}}}); err != nil {
		t.Fatal(err)
	}
	topic := createTestWorktree(t, srv)
	base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	t.Chdir(base)
	runGitOut(t, base, "config", "user.email", testGitAuthorEmail)
	runGitOut(t, base, "config", "user.name", testGitAuthorName)
	baseBranch := runGitOut(t, base, "symbolic-ref", "--short", "HEAD")
	before := runGitOut(t, base, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(topic, "topic.txt"), []byte("only the topic"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, topic, "add", "topic.txt")
	runGitOut(t, topic, "commit", "-m", "topic")
	wantTree := runGitOut(t, topic, "rev-parse", "HEAD^{tree}")

	hooks := t.TempDir()
	runGitOut(t, base, "config", "core.hooksPath", filepath.ToSlash(hooks))
	const barrier = `#!/bin/sh
test "$1" = 1 || exit 1
dir=$(dirname "$0")
touch "$dir/ready"
i=0
while ! test -f "$dir/release"; do
  i=$((i+1))
  test "$i" -lt 300 || exit 1
  sleep 0.05
done
`
	if err := os.WriteFile(filepath.Join(hooks, "post-merge"), []byte(barrier), 0755); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	merger := dialOpenSession(t, ctx, url, "merger")
	writer := dialOpenSession(t, ctx, url, "writer")
	release := func() {
		if err := os.WriteFile(filepath.Join(hooks, "release"), nil, 0600); err != nil {
			t.Error(err)
		}
	}
	defer release()
	sendSessionFrame(t, ctx, merger, map[string]any{"type": "checkout.merge.request", "requestId": "squash", "cwd": topic, "baseRef": baseBranch, "strategy": "squash", "requireCleanTarget": true})
	waitForCondition(t, 15*time.Second, func() bool { _, err := os.Stat(filepath.Join(hooks, "ready")); return err == nil }, "squash post-merge hook")
	if got := runGitOut(t, base, "diff", "--cached", "--name-only"); got != "topic.txt" {
		t.Fatalf("staged during squash: %q", got)
	}
	for index, competing := range []struct {
		method, cwd string
		request     map[string]any
	}{
		{"checkout.commit", base, map[string]any{"addAll": true}},
		{"checkout.commit", base, map[string]any{"message": "unrelated commit", "addAll": false}},
		{"checkout.commit", ".", map[string]any{"message": "relative path commit", "addAll": false}},
		{"checkout.discard_changes", base, map[string]any{"paths": []string{"topic.txt"}}},
		{"checkout.stash.save", base, map[string]any{"branch": baseBranch}},
		{"checkout.stash.pop", base, map[string]any{"stashIndex": 0}},
		{"checkout.pull", base, map[string]any{}},
		{"checkout.switch_branch", base, map[string]any{"branch": "feature/x"}},
		{"checkout.rename_branch", topic, map[string]any{"branch": "renamed-topic"}},
	} {
		req := competing.request
		req["type"] = competing.method + ".request"
		req["cwd"] = competing.cwd
		req["requestId"] = competing.method + "-" + strconv.Itoa(index)
		sendSessionFrame(t, ctx, writer, req)
		other := readUntilSessionType(t, ctx, writer, competing.method+".response", "")
		failure, _ := other["error"].(map[string]any)
		message, _ := failure["message"].(string)
		busy := other["success"] == false && strings.Contains(message, "another Git operation")
		if !busy {
			t.Fatalf("competing %s in %q was not refused as busy: %+v", competing.method, competing.cwd, other)
		}
	}
	release()
	merged := readUntilSessionType(t, ctx, merger, "checkout.merge.response", "")
	if merged["success"] != true {
		t.Fatalf("squash: %+v", merged)
	}
	if got := runGitOut(t, base, "log", "-1", "--format=%P %T"); got != before+" "+wantTree {
		t.Fatalf("wrong squash parent/tree: %s", got)
	}
	if got := runGitOut(t, base, "status", "--porcelain"); got != "" {
		t.Fatalf("unexpected changes: %s", got)
	}

	// The same message-less request after the squash should see a clean index
	// and the regular message-required response, not a lingering busy gate.
	sendSessionFrame(t, ctx, writer, map[string]any{"type": "checkout.commit.request", "requestId": "after", "cwd": base, "addAll": true})
	after := readUntilSessionType(t, ctx, writer, "checkout.commit.response", "")
	failure, _ := after["error"].(map[string]any)
	if failure["code"] != "message_required" {
		t.Fatalf("commit after squash: %+v", after)
	}
}

func TestLocalMergeUsesLocalBranchBeforeFirstFetch(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	base := t.TempDir()
	gitInit(t, base)
	baseRef := runGitOut(t, base, "symbolic-ref", "HEAD")
	origin := t.TempDir()
	runGitOut(t, origin, "init", "--bare", "-q")
	runGitOut(t, base, "remote", "add", "origin", origin)
	topic := createTestWorktreeWorkspace(t, srv, base, map[string]any{"worktreeSlug": "unpublished"}).Cwd
	runGitOut(t, topic, "commit", "--allow-empty", "-m", "topic")
	status := workspace.GetCheckoutStatus(t.Context(), topic, "probe")
	if status.BaseRef == nil {
		t.Fatal("new worktree has no comparison base")
	}
	if *status.BaseRef != baseRef {
		t.Fatalf("new worktree compares against %q, want %q", *status.BaseRef, baseRef)
	}
	counts, _ := status.AheadBehind.(map[string]int)
	if counts["ahead"] != 1 {
		t.Fatalf("topic commit not available to merge: %+v", status.AheadBehind)
	}
}
