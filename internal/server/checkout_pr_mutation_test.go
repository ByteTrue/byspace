package server

import (
	"context"
	"fmt"
	"os"

	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutPullRequestMutation(t *testing.T) {
	testutil.IsolateFileGit(t)
	forgefixture.Install(t, "gh", nil)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	runGitOut(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")
	runGitOut(t, root, "tag", "feature/x", "HEAD")
	if target := workspace.ResolvePRLookupTarget(t.Context(), topic); target == nil || target.HeadRef != "feature/x" {
		t.Fatalf("status selected another branch: %+v", target)
	}
	sha := runGitOut(t, topic, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	const lookup = "api graphql --hostname github.com -f owner=acme -f name=app -f head=feature/x -f query="
	const result = `{"data":{"result":{"pullRequest":{"id":"PR_7"}}}}`
	const body = `{"data":{"repository":{"nameWithOwner":"acme/app","squashMergeAllowed":true,"autoMergeAllowed":true,"pullRequests":{"totalCount":1,"nodes":[{"id":"PR_7","number":7,"state":"OPEN","isDraft":false,"headRefName":"feature/x","baseRefName":"main","headRefOid":"%s","headRepositoryOwner":{"login":"acme"},"mergeable":"MERGEABLE","isInMergeQueue":false,"isMergeQueueEnabled":false,"autoMergeRequest":%s,"mergeStateStatus":"%s","viewerCanEnableAutoMerge":true,"viewerCanDisableAutoMerge":true}]}}}}`
	clean := fmt.Sprintf(body, sha, "null", "CLEAN")
	blocked := fmt.Sprintf(body, sha, "null", "BLOCKED")
	scheduled := fmt.Sprintf(body, sha, `{"enabledAt":"2026-01-01T00:00:00Z"}`, "BLOCKED")
	const prefix = "api graphql --hostname github.com -f id=PR_7"
	method := prefix + " -f sha=" + sha + " -f method=SQUASH -f query=mutation($id:ID!,$sha:GitObjectID!,$method:PullRequestMergeMethod!){result:"
	const tail = "(input:{pullRequestId:$id,expectedHeadOid:$sha,mergeMethod:$method}){pullRequest{id}}}"
	const merge = "checkout.pr.merge"
	const auto = "checkout.forge.set_auto_merge"
	for _, binary := range []string{"glab", "tea"} {
		forgefixture.Install(t, binary, nil)
	}
	for _, tc := range []struct {
		name, op, read, write string
		enabled               bool
		refusal               string
	}{
		{"direct", merge, clean, method + "mergePullRequest" + tail, false, ""},
		{"schedule", auto, blocked, method + "enablePullRequestAutoMerge" + tail, true, ""},
		{"cancel", auto, scheduled, prefix + " -f query=mutation($id:ID!){result:disablePullRequestAutoMerge(input:{pullRequestId:$id}){pullRequest{id}}}", false, ""},
		{"replaced schedule", auto, scheduled, "", false, "changed before dispatch"},
		{"changed after lookup", merge, clean, "", false, "changed before dispatch"},
		{"readiness changed", merge, clean, "", false, "not ready"},
		{"stale", merge, strings.ReplaceAll(clean, sha, "stale"), "", false, "target changed"},
		{"missing", merge, "", "", false, "incomplete"},
		{"malformed", auto, "{", "", true, "incomplete"},
		{"inactive", auto, clean, "", false, "cancellation"},
		{"partial", merge, `{"errors":[{}],"data":{}}`, "", false, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BYSPACE_FIXTURE_CALL_LOG", "1")
			var next string
			switch tc.name {
			case "replaced schedule":
				next = strings.ReplaceAll(scheduled, "2026-01-01", "2026-01-02")
			case "changed after lookup":
				next = strings.ReplaceAll(clean, "PR_7", "PR_8")
			case "readiness changed":
				next = blocked
			}
			write := forgefixture.Rule{Args: tc.write, Stdout: result}
			if tc.refusal != "" {
				write.Args = prefix
				write.Prefix = true
			}
			logPath := forgefixture.Install(t, "gh", []forgefixture.Rule{{Args: lookup, Prefix: true, Stdout: tc.read, NextStdout: next}, write})
			req := map[string]any{"type": tc.op + ".request", "requestId": tc.name, "cwd": topic}
			if tc.op == auto {
				req["enabled"] = tc.enabled
			}
			if tc.op == merge || tc.enabled {
				req["mergeMethod"] = "squash"
			}
			sendSessionFrame(t, ctx, ws, req)
			response := readUntilSessionType(t, ctx, ws, tc.op+".response", "")
			calls, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			if next != "" && strings.Count(string(calls), "query=query(") != 2 {
				t.Fatalf("expected two lookup calls: %s", calls)
			}
			if strings.Contains(string(calls), "pr merge") {
				t.Fatal("unexpected implicit PR merge command")
			}
			wantWrites := 0
			if tc.refusal == "" {
				wantWrites = 1
			}
			if got := strings.Count(string(calls), "query=mutation("); got != wantWrites {
				t.Fatalf("writes=%d want %d", got, wantWrites)
			}
			if response["requestId"] != tc.name || response["success"] != (tc.refusal == "") {
				t.Fatalf("response: %+v", response)
			}
			if !strings.Contains(fmt.Sprint(response["error"]), tc.refusal) {
				t.Fatalf("wrong refusal: %+v", response)
			}
		})
	}
}
