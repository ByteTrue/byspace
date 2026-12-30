package workspace

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
)

// The PR pane sends only workflowRunId for a Gitea Actions row, plus the change request number so
// the run resolves against that PR's head commit rather than whatever branch happens to be checked
// out. Both routing fields must reach the adapter.
func TestGiteaCheckDetailsUsesWorkflowRunIDAndChangeRequestNumber(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitea.example.com/acme/app.git", "feature")
	forgefixture.Install(t, "tea", []forgefixture.Rule{
		{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8","headSha":"pr-head-sha","state":"closed"}`},
		{Args: "api repos/acme/app/commits/pr-head-sha/status", Stdout: `{"state":"success","statuses":[],"total_count":0}`},
		{Args: "api repos/acme/app/actions/tasks?", Prefix: true, Stdout: `{"total_count":1,"workflow_runs":[{"id":7001,"name":"e2e","head_sha":"pr-head-sha","run_number":3,"status":"failure","workflow_id":"e2e.yml","url":"https://gitea.example.com/acme/app/actions/runs/7001"}]}`},
	})

	details, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
		RepoOwner:           "acme",
		RepoName:            "app",
		WorkflowRunID:       7001,
		ChangeRequestNumber: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	if details["checkRunId"] != int64(7001) || details["workflowRunId"] != int64(7001) {
		t.Fatalf("identity: %+v", details)
	}
	if details["name"] != "e2e" || details["status"] != "failure" || details["conclusion"] != "failure" {
		t.Fatalf("status fields: %+v", details)
	}
	if details["url"] != "https://gitea.example.com/acme/app/actions/runs/7001" ||
		details["detailsUrl"] != "https://gitea.example.com/acme/app/actions/runs/7001" {
		t.Fatalf("links: %+v", details)
	}
	output, ok := details["output"].(map[string]any)
	if !ok || output["title"] != "e2e" || output["summary"] != "e2e.yml" || output["text"] != nil {
		t.Fatalf("output: %#v", details["output"])
	}
	if annotations, ok := details["annotations"].([]map[string]any); !ok || len(annotations) != 0 {
		t.Fatalf("annotations: %#v", details["annotations"])
	}
	if failedJobs, ok := details["failedJobs"].([]map[string]any); !ok || len(failedJobs) != 0 {
		t.Fatalf("failedJobs: %#v", details["failedJobs"])
	}
	if details["truncated"] != false {
		t.Fatalf("truncated: %v", details["truncated"])
	}
	if _, present := details["pipeline"]; present {
		t.Fatalf("Gitea detail must not invent a pipeline: %+v", details)
	}
}

// A commit status row is addressed by checkRunId and resolved through the current branch's PR.
func TestGiteaCheckDetailsCommitStatusOnCurrentBranch(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitea.example.com/acme/app.git", "feature")
	forgefixture.Install(t, "tea", []forgefixture.Rule{
		{Args: "pr list --fields", Prefix: true, Stdout: `[{"index":"5","state":"open","url":"https://gitea.example.com/acme/app/pulls/5","title":"Fix","head":"feature","base":"main"}]`},
		{Args: "pr 5 -o json", Stdout: `{"index":5,"url":"https://gitea.example.com/acme/app/pulls/5","headSha":"abc123"}`},
		{Args: "api repos/acme/app/commits/abc123/status", Stdout: `{"state":"pending","statuses":[{"id":2,"status":"pending","context":"ci/lint","target_url":"https://ci.example.com/lint","url":"https://gitea.example.com/acme/app/statuses/2","description":"Lint running"}]}`},
	})

	details, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
		RepoOwner:  "acme",
		RepoName:   "app",
		CheckRunID: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if details["checkRunId"] != int64(2) || details["name"] != "ci/lint" {
		t.Fatalf("identity: %+v", details)
	}
	if details["status"] != "pending" || details["conclusion"] != "pending" {
		t.Fatalf("status: %+v", details)
	}
	if details["url"] != "https://ci.example.com/lint" || details["detailsUrl"] != "https://gitea.example.com/acme/app/statuses/2" {
		t.Fatalf("links: %+v", details)
	}
	output, ok := details["output"].(map[string]any)
	if !ok || output["title"] != "ci/lint" || output["summary"] != "Lint running" || output["text"] != nil {
		t.Fatalf("output: %#v", details["output"])
	}
	if _, present := details["workflowRunId"]; present {
		t.Fatalf("commit status detail must not carry workflowRunId: %+v", details)
	}
}

func TestGiteaCheckDetailsRejectsInvalidAndStaleReferences(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitea.example.com/acme/app.git", "feature")

	t.Run("missing address", func(t *testing.T) {
		_, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{RepoOwner: "acme", RepoName: "app"})
		if err == nil || !strings.Contains(err.Error(), "requires a checkRunId or workflowRunId") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("conflicting ids", func(t *testing.T) {
		_, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
			RepoOwner: "acme", RepoName: "app", CheckRunID: 2, WorkflowRunID: 3,
		})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("stale workflow run on another head", func(t *testing.T) {
		forgefixture.Install(t, "tea", []forgefixture.Rule{
			{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8","headSha":"pr-head-sha"}`},
			{Args: "api repos/acme/app/commits/pr-head-sha/status", Stdout: `{"state":"success","statuses":[],"total_count":0}`},
			{Args: "api repos/acme/app/actions/tasks?", Prefix: true, Stdout: `{"total_count":1,"workflow_runs":[{"id":7001,"name":"e2e","head_sha":"different-head","run_number":3,"status":"failure","workflow_id":"e2e.yml"}]}`},
		})
		_, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
			RepoOwner: "acme", RepoName: "app", WorkflowRunID: 7001, ChangeRequestNumber: 8,
		})
		if err == nil || !strings.Contains(err.Error(), "was not found") || !strings.Contains(err.Error(), "pr-head-sha") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a workflow with the same number cannot replace a missing commit status", func(t *testing.T) {
		forgefixture.Install(t, "tea", []forgefixture.Rule{
			{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8","headSha":"head"}`},
			{Args: "api repos/acme/app/commits/head/status", Stdout: `{"statuses":[]}`},
			{Args: "api repos/acme/app/actions/tasks?", Prefix: true, Stdout: `{"total_count":1,"workflow_runs":[{"id":2,"name":"different check","head_sha":"head","status":"success"}]}`},
		})
		details, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
			RepoOwner: "acme", RepoName: "app", CheckRunID: 2, ChangeRequestNumber: 8,
		})
		if err == nil || !strings.Contains(err.Error(), "was not found") || details != nil {
			t.Fatalf("missing commit status resolved as another check: %+v, %v", details, err)
		}
	})

	t.Run("pull request without head sha", func(t *testing.T) {
		forgefixture.Install(t, "tea", []forgefixture.Rule{
			{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8"}`},
		})
		_, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{
			RepoOwner: "acme", RepoName: "app", CheckRunID: 2, ChangeRequestNumber: 8,
		})
		if err == nil || !strings.Contains(err.Error(), "did not include a head SHA") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestGiteaCheckDetailsRejectsWrongPR(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitea.example.com/acme/app.git", "feature")
	forgefixture.Install(t, "tea", []forgefixture.Rule{
		{Args: "pr 8 -o json", Stdout: `{"index":9,"url":"https://gitea.example.com/acme/app/pulls/9","headSha":"other"}`},
		{Args: "api repos/acme/app/commits/other/status", Stdout: `{"statuses":[{"id":2,"status":"success","context":"wrong"}]}`},
	})
	got, err := GetCheckDetails(t.Context(), "gitea", repo, CheckDetailsOptions{RepoOwner: "acme", RepoName: "app", ChangeRequestNumber: 8, CheckRunID: 2})
	if err == nil || got != nil {
		t.Fatalf("wrong PR checks: %+v %v", got, err)
	}
}
