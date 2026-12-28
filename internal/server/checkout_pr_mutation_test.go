package server

import (
	"context"
	"fmt"
	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
	"strings"
	"testing"
	"time"
)

func TestCheckoutPullRequestMutation(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	runGitOut(t, root, "remote", "add", "origin", "https://github.com/acme/app.git")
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
		{"stale", merge, strings.ReplaceAll(clean, sha, "stale"), "", false, "target changed"},
		{"missing", merge, "", "", false, "incomplete"},
		{"malformed", auto, "{", "", true, "incomplete"},
		{"inactive", auto, clean, "", false, "cancellation"},
		{"partial", merge, `{"errors":[{}],"data":{}}`, "", false, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Any write on a refusal path would return success and fail the assertion.
			write := forgefixture.Rule{Args: tc.write, Stdout: result}
			if tc.refusal != "" {
				write.Args = prefix
				write.Prefix = true
			}
			forgefixture.Install(t, "gh", []forgefixture.Rule{{Args: lookup, Prefix: true, Stdout: tc.read}, write})
			req := map[string]any{"type": tc.op + ".request", "requestId": tc.name, "cwd": topic}
			if tc.op == auto {
				req["enabled"] = tc.enabled
			}
			if tc.op == merge || tc.enabled {
				req["mergeMethod"] = "squash"
			}
			sendSessionFrame(t, ctx, ws, req)
			response := readUntilSessionType(t, ctx, ws, tc.op+".response", "")
			if response["requestId"] != tc.name || response["success"] != (tc.refusal == "") {
				t.Fatalf("response: %+v", response)
			}
			if !strings.Contains(fmt.Sprint(response["error"]), tc.refusal) {
				t.Fatalf("wrong refusal: %+v", response)
			}
		})
	}
}
