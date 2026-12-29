package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const glAutoList = glAPI + "projects/17/merge_requests?state=opened&source_branch=feature%2Fx&per_page=2"
const glAutoDetail = glAPI + "projects/17/merge_requests/42"

func TestCheckoutGitLabAutoMerge(t *testing.T) {
	testutil.IsolateFileGit(t)
	t.Setenv("BYSPACE_FIXTURE_CALL_LOG", "1")
	gh := forgefixture.Install(t, "gh", nil)
	if err := os.WriteFile(gh, nil, 0600); err != nil {
		t.Fatal(err)
	}
	srv := newWorktreeArchiveTestServer(t)
	// Keep background MR status polls out of the per-request forge call log.
	srv.resolvePRTarget = func(context.Context, string) *workspace.PRPollTarget { return nil }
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

	const cancel = glAutoDetail + "/cancel_merge_when_pipeline_succeeds --method POST"
	const schedule = glAPI + "graphql"
	const accepted = `{"data":{"mergeRequestAccept":{"mergeRequest":{"iid":"42"},"errors":[]}}}`
	active := `{"iid":42,"source_project_id":17,"target_project_id":17,"source_branch":"feature/x","target_branch":"main","web_url":"` + glURL + `","sha":"` + sha + `","state":"opened","squash_on_merge":false,"draft":false,"merge_when_pipeline_succeeds":false,"has_conflicts":false,"detailed_merge_status":"ci_still_running","head_pipeline":{"id":77,"sha":"` + sha + `","status":"running"}}`
	queued := strings.Replace(active, "succeeds\":false", "succeeds\":true", 1)
	const query = `mutation($project:ID!,$iid:String!,$sha:String!,$squash:Boolean!){
 mergeRequestAccept(input:{projectPath:$project,iid:$iid,sha:$sha,squash:$squash,strategy:MERGE_WHEN_CHECKS_PASS}){
  mergeRequest{iid} errors
 }
}`
	post := schedule + " --method POST -f query=" + query + " -f project=org/team/app -f iid=42 -f sha=" + sha + " -F squash="
	const confirm = glAutoDetail + " --method GET"
	mergeCalls := []string{post + "false", confirm}
	squashCalls := []string{post + "true", confirm}
	cancelCalls := []string{cancel, confirm}
	for _, tc := range []struct {
		name, policy, mr string
		methods          []string
		cancel           bool
	}{
		{"squash required", "always", active, []string{"squash"}, false},
		{"squash forbidden", "never", active, []string{"merge"}, false},
		{"unknown policy", "unknown", active, nil, false},
		{"remote moved", "default_on", strings.ReplaceAll(active, sha, "other"), nil, false},
		{"cancel current", "always", queued, nil, true},
		{"cancel moved", "always", strings.ReplaceAll(queued, sha, "other"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := strings.Replace(glProject, "default_off", tc.policy, 1)
			forgefixture.Install(t, "glab", []forgefixture.Rule{
				{Args: glAuth}, {Args: glLookup, Stdout: project},
				{Args: "mr list ", Prefix: true, Stdout: "[" + tc.mr + "]"},
				{Args: "mr view 42 -F json", Stdout: tc.mr},
				{Args: "ci get ", Prefix: true, Stdout: `{"status":"running"}`},
			})
			status, err := workspace.GetPRStatus(t.Context(), topic)
			if err != nil {
				t.Fatal(err)
			}
			facts, ok := status["forgeSpecific"].(map[string]any)
			methods, typed := facts["autoMergeMethods"].([]string)
			correct := slices.Equal(methods, tc.methods) && facts["canCancelAutoMerge"] == tc.cancel
			if !ok || !typed || !correct {
				t.Fatalf("wrong GitLab options: %+v", status)
			}
		})
	}
	for _, tc := range []struct {
		name                                         string
		enabled                                      bool
		method, initial, recheck, readback, response string
		exit                                         int
		success                                      bool
		calls                                        []string
	}{
		{"schedule", true, "merge", active, "", queued, accepted, 0, true, mergeCalls},
		{"squash", true, "squash", active, "", strings.Replace(queued, `"squash_on_merge":false`, `"squash_on_merge":true`, 1), accepted, 0, true, squashCalls},
		{"wrong strategy", true, "squash", active, "", queued, accepted, 0, false, squashCalls},
		{"cancel with method", false, "squash", queued, "", active, `{"status":"success"}`, 0, false, nil},
		{"cancel", false, "", queued, "", active, `{"status":"success"}`, 0, true, cancelCalls},
		{"permission", true, "merge", active, "", active, "", 1, false, mergeCalls},
		{"cancel refused", false, "", queued, "", queued, "", 1, false, cancelCalls},
		{"lost response", true, "merge", active, "", queued, "", 1, false, mergeCalls},
		{"stale read", true, "merge", active, "", active, accepted, 0, false, mergeCalls},
		{"graphql error", true, "merge", active, "", queued, `{"data":{"mergeRequestAccept":{"errors":["denied"]}}}`, 0, false, mergeCalls},
		{"changed head after cancel", false, "", queued, "", strings.Replace(active, sha, "other", 1), `{"status":"success"}`, 0, false, cancelCalls},
		{"rebase", true, "rebase", active, "", "", "", 0, false, nil},
		{"already queued", true, "merge", queued, "", "", "", 0, false, nil},
		{"not queued", false, "", active, "", "", "", 0, false, nil},
		{"pipeline finished", true, "merge", active, strings.Replace(active, "running\"}", "success\"}", 1), "", "", 0, false, nil},
		{"wrong pipeline head", true, "merge", active, strings.Replace(active, sha+`","status"`, `other","status"`, 1), "", "", 0, false, nil},
		{"conflict", true, "merge", active, strings.Replace(active, `"has_conflicts":false`, `"has_conflicts":true`, 1), "", "", 0, false, nil},
		{"pipeline replaced", true, "merge", active, strings.Replace(active, `"id":77`, `"id":78`, 1), "", "", 0, false, nil},
		{"missing pipeline", true, "merge", active, strings.Replace(active, "head_pipeline", "missing", 1), "", "", 0, false, nil},
		{"draft", true, "merge", active, strings.Replace(active, "draft\":false", "draft\":true", 1), "", "", 0, false, nil},
		{"fork", true, "merge", active, strings.Replace(active, "source_project_id\":17", "source_project_id\":9", 1), "", "", 0, false, nil},
		{"host", false, "", queued, strings.Replace(queued, glURL, "https://other.test/42", 1), "", "", 0, false, nil},
		{"branch", false, "", queued, strings.Replace(queued, "feature/x", "main", 1), "", "", 0, false, nil},
		{"base", true, "merge", active, strings.Replace(active, "main", "other", 1), "", "", 0, false, nil},
		{"project", true, "merge", active, strings.Replace(active, "target_project_id\":17", "target_project_id\":2", 1), "", "", 0, false, nil},
		{"sha", false, "", queued, strings.Replace(queued, sha, "other", 1), "", "", 0, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := forgefixture.Install(t, "glab", []forgefixture.Rule{
				{Args: glAuth}, {Args: glLookup, Stdout: glProject}, {Args: glAutoList, Stdout: "[" + tc.initial + "]"},
				{Args: glAutoDetail, Stdout: tc.initial, NextStdout: tc.recheck},
				{Args: cancel, Stdout: tc.response, Exit: tc.exit, Stderr: "secret"},
				{Args: schedule, Prefix: true, Stdout: tc.response, Exit: tc.exit, Stderr: "secret"},
				{Args: confirm, Stdout: tc.readback},
			})
			if err := os.WriteFile(log, nil, 0600); err != nil {
				t.Fatal(err)
			}
			sendSessionFrame(t, t.Context(), ws, map[string]any{"type": op + ".request", "requestId": t.Name(), "cwd": topic, "enabled": tc.enabled, "mergeMethod": tc.method})
			got := readUntilSessionType(t, t.Context(), ws, op+".response", "")
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			identity := got["enabled"] == tc.enabled && got["requestId"] == t.Name()
			correct := got["success"] == tc.success && (got["error"] == nil) == tc.success
			if !identity || !correct || strings.Contains(fmt.Sprint(got), "secret") {
				t.Fatalf("%v\n%s", got, data)
			}
			// Exclude only known preflight reads. Every other invocation must match in order.
			calls := gitLabAutoMergeCalls(t, data)
			if !slices.Equal(calls, tc.calls) {
				t.Fatalf("want %q, got %q", tc.calls, calls)
			}
		})
	}
	data, err := os.ReadFile(gh)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatal(string(data))
	}
}

func gitLabAutoMergeCalls(t *testing.T, data []byte) []string {
	t.Helper()

	var calls []string
	for line := range strings.Lines(string(data)) {
		var call string
		if err := json.Unmarshal([]byte(line), &call); err != nil {
			t.Fatal(err)
		}
		switch call {
		case glAuth, glLookup, glAutoList, glAutoDetail:
			continue
		}
		calls = append(calls, call)
	}
	return calls
}
