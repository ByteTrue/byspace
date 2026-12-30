package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
)

// An Actions check has no check-run ID. A conflicting reference must fail
// without losing the next request for the PR's actual workflow run.
func TestCheckDetailsHandlerRoutesWorkflowRunAfterConflictingIDs(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	repo := forgefixture.Repo(t, "https://gitea.example.com/acme/app.git", "feature")
	forgefixture.Install(t, "tea", []forgefixture.Rule{
		{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8","headSha":"pr-head-sha","state":"closed"}`},
		{Args: "api repos/acme/app/actions/tasks?", Prefix: true, Stdout: `{"total_count":1,"workflow_runs":[{"id":7001,"name":"e2e","head_sha":"pr-head-sha","status":"failure","workflow_id":"e2e.yml"}]}`},
	})
	request := func(id string, ref map[string]any) map[string]any {
		t.Helper()
		const op = "checkout.forge.get_check_details"
		ref["type"], ref["requestId"], ref["cwd"] = op+".request", id, repo
		ref["repoOwner"], ref["repoName"], ref["changeRequestNumber"] = "acme", "app", 8
		raw, err := json.Marshal(ref)
		if err != nil {
			t.Fatal(err)
		}
		sink := &recordingSink{}
		srv.handleForgeParityOps(t.Context(), sink, op+".request", raw)
		payload := lastSessionPayload[map[string]any](t, sink, op+".response")
		if payload["requestId"] != id || payload["cwd"] != repo {
			t.Fatalf("wrong response: %+v", payload)
		}
		return payload
	}
	failed := request("conflict", map[string]any{"checkRunId": 1, "workflowRunId": 2})
	detail, _ := failed["error"].(map[string]any)
	message, _ := detail["message"].(string)
	if failed["success"] != false || failed["details"] != nil || !strings.Contains(message, "does not match") {
		t.Fatalf("expected a check reference error: %+v", failed)
	}
	response := request("retry", map[string]any{"workflowRunId": 7001})
	check, _ := response["details"].(map[string]any)
	if response["success"] != true || response["error"] != nil || check["workflowRunId"] != float64(7001) || check["name"] != "e2e" {
		t.Fatalf("expected the selected workflow run: %+v", response)
	}
}
