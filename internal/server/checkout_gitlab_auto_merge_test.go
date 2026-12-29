package server

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutGitLabAutoMerge(t *testing.T) {
	testutil.IsolateFileGit(t)
	t.Setenv("BYSPACE_FIXTURE_CALL_LOG", "1")
	gh := forgefixture.Install(t, "gh", nil)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	runGitOut(t, root, "remote", "add", "origin", glRepo+".git")
	runGitOut(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	if err := workspace.WriteWorktreeMetadata(topic, workspace.WorktreeMetadata{BaseRefName: "main", BaseRef: "refs/remotes/origin/main"}); err != nil {
		t.Fatal(err)
	}
	sha := runGitOut(t, topic, "rev-parse", "HEAD")
	ws := dialDiffSession(t, t.Context(), srv)
	const op = "checkout.forge.set_auto_merge"
	const list = glAPI + "projects/17/merge_requests?state=opened&source_branch=feature%2Fx&per_page=2"
	const detail = glAPI + "projects/17/merge_requests/42"
	const cancel = detail + "/cancel_merge_when_pipeline_succeeds --method POST"
	const schedule = glAPI + "graphql"
	const accepted = `{"data":{"mergeRequestAccept":{"mergeRequest":{"iid":"42"},"errors":[]}}}`
	active := `{"iid":42,"source_project_id":17,"target_project_id":17,"source_branch":"feature/x","target_branch":"main","web_url":"` + glURL + `","sha":"` + sha + `","state":"opened","draft":false,"merge_when_pipeline_succeeds":false,"has_conflicts":false,"detailed_merge_status":"ci_still_running","head_pipeline":{"id":77,"sha":"` + sha + `","status":"running"}}`
	queued := strings.Replace(active, "succeeds\":false", "succeeds\":true", 1)
	for _, tc := range []struct {
		name, method, before, second, after, response string
		exit                                          int
		success                                       bool
	}{
		{"schedule", "merge", active, "", queued, accepted, 0, true},
		{"squash", "squash", active, "", queued, accepted, 0, true},
		{"cancel", "", queued, "", active, `{"status":"success"}`, 0, true},
		{"permission", "merge", active, "", active, "", 1, false},
		{"cancel refused", "", queued, "", queued, "", 1, false},
		{"lost response", "merge", active, "", queued, "", 1, false},
		{"stale read", "merge", active, "", active, accepted, 0, false},
		{"graphql error", "merge", active, "", queued, `{"data":{"mergeRequestAccept":{"errors":["denied"]}}}`, 0, false},
		{"changed head after cancel", "", queued, "", strings.Replace(active, sha, "other", 1), `{"status":"success"}`, 0, false},
		{"rebase", "rebase", active, "", "", "", 0, false},
		{"already queued", "merge", queued, "", "", "", 0, false},
		{"not queued", "", active, "", "", "", 0, false},
		{"pipeline finished", "merge", active, strings.Replace(active, "running\"}", "success\"}", 1), "", "", 0, false},
		{"wrong pipeline head", "merge", active, strings.Replace(active, sha+`","status"`, `other","status"`, 1), "", "", 0, false},
		{"conflict", "merge", active, strings.Replace(active, `"has_conflicts":false`, `"has_conflicts":true`, 1), "", "", 0, false},
		{"pipeline replaced", "merge", active, strings.Replace(active, `"id":77`, `"id":78`, 1), "", "", 0, false},
		{"missing pipeline", "merge", active, strings.Replace(active, "head_pipeline", "missing", 1), "", "", 0, false},
		{"draft", "merge", active, strings.Replace(active, "draft\":false", "draft\":true", 1), "", "", 0, false},
		{"fork", "merge", active, strings.Replace(active, "source_project_id\":17", "source_project_id\":9", 1), "", "", 0, false},
		{"host", "", queued, strings.Replace(queued, glURL, "https://other.test/42", 1), "", "", 0, false},
		{"branch", "", queued, strings.Replace(queued, "feature/x", "main", 1), "", "", 0, false},
		{"base", "merge", active, strings.Replace(active, "main", "other", 1), "", "", 0, false},
		{"project", "merge", active, strings.Replace(active, "target_project_id\":17", "target_project_id\":2", 1), "", "", 0, false},
		{"sha", "", queued, strings.Replace(queued, sha, "other", 1), "", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enable := tc.method != ""
			write := cancel
			if enable {
				write = schedule
			}
			log := forgefixture.Install(t, "glab", []forgefixture.Rule{
				{Args: glAuth}, {Args: glLookup, Stdout: glProject}, {Args: list, Stdout: "[" + tc.before + "]"},
				{Args: detail, Stdout: tc.before, NextStdout: tc.second},
				{Args: write, Prefix: enable, Stdout: tc.response, Exit: tc.exit, Stderr: "secret"},
				{Args: detail + " --method GET", Stdout: tc.after},
			})
			sendSessionFrame(t, t.Context(), ws, map[string]any{"type": op + ".request", "requestId": t.Name(), "cwd": topic, "enabled": enable, "mergeMethod": tc.method})
			got := readUntilSessionType(t, t.Context(), ws, op+".response", "")
			data, err := os.ReadFile(log)
			if err != nil && !(tc.method == "rebase" && os.IsNotExist(err)) {
				t.Fatal(err)
			}
			calls := string(data)
			if got["enabled"] != enable || got["requestId"] != t.Name() || got["success"] != tc.success || strings.Contains(fmt.Sprint(got), "secret") {
				t.Fatalf("%v\n%s", got, calls)
			}
			writes := strings.Count(calls, " --method POST") + strings.Count(calls, "mr merge")
			if tc.after == "" {
				if writes != 0 || strings.Contains(calls, "graphql") {
					t.Fatalf("unsafe write: %s", calls)
				}
				return
			}
			if writes != 1 || !strings.Contains(calls, write) || !strings.HasSuffix(strings.TrimSpace(calls), detail+" --method GET\"") {
				t.Fatalf("expected one write then reconciliation: %s", calls)
			}
			if enable {
				for _, arg := range []string{"mergeRequestAccept", "strategy:MERGE_WHEN_CHECKS_PASS", "sha:$sha", "squash:$squash", "projectPath:$project", "iid:$iid", "project=org/team/app", "iid=42", "sha=" + sha, fmt.Sprintf("-F squash=%t", tc.method == "squash")} {
					if !strings.Contains(calls, arg) {
						t.Fatalf("missing %s: %s", arg, calls)
					}
				}
			}
		})
	}
	if data, _ := os.ReadFile(gh); len(data) > 0 {
		t.Fatal(string(data))
	}
}
