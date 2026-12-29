package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const (
	glAPI     = "api --hostname gitlab.example.test "
	glRepo    = "https://gitlab.example.test/org/team/app"
	glProject = `{"id":17,"path_with_namespace":"org/team/app","web_url":"` + glRepo + `","squash_option":"default_off"}`
	glLookup  = glAPI + "projects/org%2Fteam%2Fapp"
	glURL     = glRepo + "/-/merge_requests/42"
)

func TestCheckoutGitLabMutation(t *testing.T) {
	testutil.IsolateFileGit(t)
	t.Setenv("BYSPACE_FIXTURE_CALL_LOG", "1")
	gh := forgefixture.Install(t, "gh", nil)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	bare := t.TempDir()
	runGitOut(t, bare, "init", "--bare", "-b", "main")
	runGitOut(t, root, "remote", "add", "origin", glRepo+".git")
	runGitOut(t, root, "config", "url."+filepath.ToSlash(bare)+".insteadOf", glRepo+".git")
	runGitOut(t, root, "push", "origin", "HEAD:refs/heads/release/next")
	if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{BaseRefName: "release/next", BaseRef: "refs/remotes/origin/release/next"}); err != nil {
		t.Fatal(err)
	}
	sha := runGitOut(t, topic, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	request := func(t *testing.T, op string, fields map[string]any) map[string]any {
		t.Helper()
		fields["type"] = "checkout.pr." + op + ".request"
		fields["cwd"] = topic
		fields["requestId"] = t.Name()
		sendSessionFrame(t, ctx, ws, fields)
		result := readUntilSessionType(t, ctx, ws, "checkout.pr."+op+".response", "")
		if result["requestId"] != t.Name() {
			t.Fatalf("wrong response: %+v", result)
		}
		return result
	}
	mr := `{"iid":42,"source_project_id":17,"target_project_id":17,"source_branch":"feature/x","target_branch":"release/next","web_url":"` + glURL + `","sha":"` + sha + `","state":"opened","draft":true}`
	t.Run("linked checkout busy", func(t *testing.T) {
		err := workspace.WithCheckoutMutation(ctx, root, func() error {
			for _, op := range []string{"merge", "create"} {
				got := request(t, op, map[string]any{"mergeMethod": "merge", "title": "Test", "body": "Details"})
				if !strings.Contains(fmt.Sprint(got["error"]), "another Git operation") {
					t.Fatalf("%s escaped gate: %+v", op, got)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		log := forgefixture.Install(t, "glab", []forgefixture.Rule{{Args: glAPI + "user", Exit: 1, Stderr: "private diagnostic"}})
		for _, op := range []string{"create", "merge"} {
			got := request(t, op, map[string]any{"mergeMethod": "merge", "title": "Test", "body": "Details"})
			message := fmt.Sprint(got["error"])
			if !strings.Contains(message, "authentication") || strings.Contains(message, "private diagnostic") {
				t.Fatalf("wrong auth result: %+v", got)
			}
		}
		calls, err := os.ReadFile(log)
		if err != nil || strings.Contains(string(calls), "POST") || strings.Contains(string(calls), "mr merge") || runGitOut(t, bare, "for-each-ref", "refs/heads/feature/x") != "" {
			t.Fatalf("signed out publication: %s (%v)", calls, err)
		}
	})
	t.Run("draft", func(t *testing.T) {
		log := forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: glAPI + "user", Stdout: `{"id":9}`},
			{Args: glLookup, Stdout: glProject},
			{Args: glAPI + "projects/17/repository/branches/feature%2Fx", Stdout: `{"name":"feature/x","commit":{"id":"` + sha + `"}}`},
			{Args: glAPI + "projects/17/merge_requests --method POST -f source_branch=feature/x -f target_branch=release/next -F target_project_id=17 -f title=Draft: Test MR -f description=Details", Stdout: mr},
		})
		got := request(t, "create", map[string]any{"baseRef": "origin/release/next", "title": "Test MR", "body": "Details", "draft": true})
		if got["url"] != glURL || got["number"] != float64(42) || got["error"] != nil {
			calls, _ := os.ReadFile(log)
			t.Fatalf("create: %+v calls=%s", got, calls)
		}
		if runGitOut(t, bare, "rev-parse", "refs/heads/feature/x") != sha {
			t.Fatal("wrong published commit")
		}
	})
	ready := strings.Replace(mr, `"draft":true`, `"draft":false,"merge_when_pipeline_succeeds":false,"has_conflicts":false,"detailed_merge_status":"mergeable"`, 1)
	const list = glAPI + "projects/17/merge_requests?state=opened&source_branch=feature%2Fx&per_page=2"
	const detail = glAPI + "projects/17/merge_requests/42"
	merge := "mr merge 42 --repo " + glRepo + " --sha " + sha + " --auto-merge=false --yes"
	for _, tc := range []struct{ name, method, flags, next, refusal string }{
		{"squash", "squash", " --squash", "", ""},
		{"merge", "merge", "", "", ""},
		{"rebase", "rebase", " --rebase", "", ""},
		{"draft after lookup", "merge", "", mr, "not ready"},
		{"conflicts", "merge", "", strings.Replace(ready, `"has_conflicts":false`, `"has_conflicts":true`, 1), "not ready"},
		{"wrong URL", "merge", "", strings.Replace(ready, glURL, "https://invalid.test/42", 1), "identity"},
		{"missing schedule", "merge", "", strings.Replace(ready, "merge_when_pipeline_succeeds", "missing", 1), "not ready"},
		{"stale", "merge", "", strings.Replace(ready, sha, "other", 1), "identity"},
		{"fork", "merge", "", strings.Replace(ready, `"source_project_id":17`, `"source_project_id":19`, 1), "identity"},
		{"unknown", "merge", "", strings.Replace(ready, `"target_project_id":17`, `"target_project_id":null`, 1), "identity"},
		{"changed base", "merge", "", strings.Replace(ready, "release/next", "main", 1), "identity"},
		{"blocked", "merge", "", strings.Replace(ready, "mergeable", "checking", 1), "not ready"},
		{"scheduled", "merge", "", strings.Replace(ready, "succeeds\":false", "succeeds\":true", 1), "not ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := forgefixture.Install(t, "glab", []forgefixture.Rule{
				{Args: glAPI + "user", Stdout: `{"id":9}`},
				{Args: glLookup, Stdout: glProject},
				{Args: list, Stdout: "[" + ready + "]"},
				{Args: detail, Stdout: ready, NextStdout: tc.next},
				{Args: merge + tc.flags},
			})
			got := request(t, "merge", map[string]any{"mergeMethod": tc.method})
			calls, _ := os.ReadFile(log)
			if got["success"] != (tc.refusal == "") || !strings.Contains(fmt.Sprint(got["error"]), tc.refusal) || strings.Contains(string(calls), "mr merge") != (tc.refusal == "") {
				t.Fatalf("merge: %+v calls=%s", got, calls)
			}
		})
	}
	t.Run("unsupported squash", func(t *testing.T) {
		log := forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: glAPI + "user", Stdout: `{"id":9}`},
			{Args: glLookup, Stdout: strings.Replace(glProject, "default_off", "never", 1)},
		})
		got := request(t, "merge", map[string]any{"mergeMethod": "squash"})
		calls, err := os.ReadFile(log)
		if err != nil || got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "unsupported") || strings.Contains(string(calls), "mr merge") {
			t.Fatalf("wrong policy result: %+v %s", got, calls)
		}
	})
	t.Run("tracked fork", func(t *testing.T) {
		fork := t.TempDir()
		runGitOut(t, fork, "init", "--bare", "-b", "main")
		const remote = "https://gitlab.example.test/alice/fork.git"
		runGitOut(t, root, "remote", "add", "fork", remote)
		runGitOut(t, root, "config", "url."+filepath.ToSlash(fork)+".insteadOf", remote)
		runGitOut(t, topic, "config", "branch.feature/x.remote", "fork")
		runGitOut(t, topic, "config", "branch.feature/x.merge", "refs/heads/feature/x")
		forkMR := strings.Replace(ready, `"source_project_id":17`, `"source_project_id":25`, 1)
		log := forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: glAPI + "user", Stdout: `{"id":9}`},
			{Args: glLookup, Stdout: glProject},
			{Args: glAPI + "projects/alice%2Ffork", Stdout: `{"id":25,"path_with_namespace":"alice/fork","web_url":"https://gitlab.example.test/alice/fork","forked_from_project":{"id":17}}`},
			{Args: glAPI + "projects/25/repository/branches/feature%2Fx", Stdout: `{"name":"feature/x","commit":{"id":"` + sha + `"}}`},
			{Args: glAPI + "projects/25/merge_requests --method POST -f source_branch=feature/x -f target_branch=release/next -F target_project_id=17 -f title=Fork -f description=Details", Stdout: forkMR},
			{Args: list, Stdout: "[" + forkMR + "]"},
			{Args: detail, Stdout: forkMR},
			{Args: merge},
		})
		created := request(t, "create", map[string]any{"baseRef": "origin/release/next", "title": "Fork", "body": "Details"})
		if created["url"] != glURL || created["error"] != nil {
			calls, _ := os.ReadFile(log)
			t.Fatalf("fork create: %+v calls=%s", created, calls)
		}
		if runGitOut(t, fork, "rev-parse", "refs/heads/feature/x") != sha {
			t.Fatal("missing fork commit")
		}
		if got := request(t, "merge", map[string]any{"mergeMethod": "merge"}); got["success"] != true {
			t.Fatalf("fork merge: %+v", got)
		}
	})
	if calls, err := os.ReadFile(gh); !os.IsNotExist(err) {
		t.Fatalf("unexpected gh call: %s (%v)", calls, err)
	}
}
