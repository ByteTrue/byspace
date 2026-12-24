package workspace

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
)

// GitHub addresses the check run by the request's repoOwner/repoName when supplied and uses the
// check run's workflow run (or the request's matching workflowRunId) for its failed jobs.
func TestGitHubCheckDetailsUsesRepoIdentityAndWorkflowRunID(t *testing.T) {
	repo := forgefixture.Repo(t, "https://github.com/acme/app.git", "main")
	forgefixture.Install(t, "gh", []forgefixture.Rule{
		{Args: "api repos/acme/app/check-runs/42", Stdout: `{"id":42,"name":"build","status":"completed","conclusion":"failure","html_url":"https://gh/1","details_url":"https://gh/2","output":{"title":"Build failed","summary":"see"},"check_suite":{"workflow_run":{"id":77}}}`},
		{Args: "api --method GET repos/acme/app/check-runs/42/annotations -f per_page=20", Stdout: `[{"path":"src/a.ts","start_line":3,"end_line":3,"annotation_level":"failure","message":"expected","title":"assert"}]`},
		{Args: "api --method GET repos/acme/app/actions/runs/77/jobs -f per_page=100", Stdout: `{"jobs":[{"id":101,"name":"job-1","status":"completed","conclusion":"failure","html_url":"https://gh/job/101"}]}`},
		{Args: "api repos/acme/app/actions/jobs/101/logs", Stdout: `last line`},
	})

	details, err := GetCheckDetails(t.Context(), "github", repo, CheckDetailsOptions{
		RepoOwner:     "acme",
		RepoName:      "app",
		CheckRunID:    42,
		WorkflowRunID: 77,
	})
	if err != nil {
		t.Fatal(err)
	}
	if details["checkRunId"] != 42 || details["workflowRunId"] != int64(77) || details["name"] != "build" {
		t.Fatalf("identity: %+v", details)
	}
	if annotations, ok := details["annotations"].([]map[string]any); !ok || len(annotations) != 1 {
		t.Fatalf("annotations: %#v", details["annotations"])
	}
	failedJobs, ok := details["failedJobs"].([]map[string]any)
	if !ok || len(failedJobs) != 1 || failedJobs[0]["jobId"] != int64(101) || failedJobs[0]["logTail"] != "last line" {
		t.Fatalf("failedJobs: %#v", details["failedJobs"])
	}
	if details["truncated"] != false {
		t.Fatalf("truncated: %v", details["truncated"])
	}
}

func TestGitHubCheckDetailsRejectsMismatchedWorkflowRunID(t *testing.T) {
	repo := forgefixture.Repo(t, "https://github.com/acme/app.git", "main")
	forgefixture.Install(t, "gh", []forgefixture.Rule{
		{Args: "api repos/acme/app/check-runs/42", Stdout: `{"id":42,"name":"build","status":"completed","check_suite":{"workflow_run_id":77}}`},
	})
	_, err := GetCheckDetails(t.Context(), "github", repo, CheckDetailsOptions{
		RepoOwner:     "acme",
		RepoName:      "app",
		CheckRunID:    42,
		WorkflowRunID: 88,
	})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err = %v", err)
	}
}
