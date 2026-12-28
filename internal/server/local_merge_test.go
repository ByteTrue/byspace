package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestLocalMergeDirection(t *testing.T) {
	for _, tc := range []struct {
		name, method, restriction string
	}{
		{"into base", "checkout.merge", ""},
		{"from base", "checkout.merge_from_base", ""},
		{"dirty base", "checkout.merge", "dirty"},
		{"dirty topic", "checkout.merge_from_base", "dirty"},
		{"locked base", "checkout.merge", "locked"},
		{"conflict", "checkout.merge", "conflict"},
		{"self merge", "checkout.merge", "self"},
		{"origin tracking base", "checkout.merge", "origin"},
		{"base not checked out", "checkout.merge", "unchecked"},
		{"operation in progress", "checkout.merge", "busy"},
		{"target outside scope", "checkout.merge", "scope"},
		{"ignored target file", "checkout.merge", "ignored"},
		{"squash into base", "checkout.merge", "squash"},
		{"stale default base", "checkout.merge", "stale-default"},
		{"recorded non-default base", "checkout.merge", "recorded-base"},
		{"already contained", "checkout.merge", "contained"},
		{"existing branch metadata", "checkout.merge", "existing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newWorktreeArchiveTestServer(t)
			topic := createTestWorktree(t, srv)
			base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
			runGitOut(t, base, "config", "user.email", "fixture@example.test")
			runGitOut(t, base, "config", "user.name", "Fixture")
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
			case "origin":
				runGitOut(t, base, "update-ref", "refs/remotes/origin/"+baseBranch, "HEAD")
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
			wantSuccess := false
			switch tc.restriction {
			case "", "origin", "squash", "recorded-base", "existing":
				wantSuccess = true
			}
			if result["success"] != wantSuccess {
				t.Fatalf("merge response: %+v", result)
			}
			baseAfter := runGitOut(t, base, "rev-parse", "HEAD")
			topicAfter := runGitOut(t, topic, "rev-parse", "HEAD")
			if tc.restriction == "scope" {
				failure, _ := result["error"].(map[string]any)
				if failure["message"] != "merge target is outside the session scope" {
					t.Fatalf("scope rejection: %+v", result)
				}
			}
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
