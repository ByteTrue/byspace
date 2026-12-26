package workspace

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
)

const gitLabPipelineFixture = `{
  "id": 306,
  "status": "failed",
  "ref": "feat/sample-change",
  "sha": "85e734528c160941f997703c63563d2587736a3e",
  "web_url": "https://gitlab.example.com/example-group/example-project/-/pipelines/306",
  "jobs": [
    {"id": 929, "name": "lint", "stage": "test", "status": "success", "allow_failure": false, "web_url": "https://gitlab.example.com/example-group/example-project/-/jobs/929", "duration": 12.3},
    {"id": 931, "name": "unit", "stage": "test", "status": "failed", "allow_failure": false, "web_url": "https://gitlab.example.com/example-group/example-project/-/jobs/931", "duration": 38.2},
    {"id": 932, "name": "flaky", "stage": "test", "status": "failed", "allow_failure": true, "web_url": "https://gitlab.example.com/example-group/example-project/-/jobs/932", "duration": 5},
    {"id": 933, "name": "deploy-prod", "stage": "deploy", "status": "skipped", "allow_failure": false, "web_url": "https://gitlab.example.com/example-group/example-project/-/jobs/933", "duration": null}
  ]
}`

// The PR pane addresses a GitLab pipeline through its merge request (fork/detached-safe) and
// carries the pipeline id it knew; a job-addressed check through the same MR routes to that MR's
// pipeline; without an MR number the pipeline id addresses it directly.
func TestGitLabCheckDetailsRoutesByMergeRequestAndPipelineID(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitlab.com/example-group/example-project.git", "feature")
	forgefixture.Install(t, "glab", []forgefixture.Rule{
		{Args: "ci get --merge-request 14 --with-job-details -F json", Stdout: gitLabPipelineFixture},
		{Args: "ci get --pipeline-id 306 --with-job-details -F json", Stdout: gitLabPipelineFixture},
	})

	for _, tc := range []struct {
		name string
		opts CheckDetailsOptions
	}{
		{name: "merge request with matching pipeline id", opts: CheckDetailsOptions{CheckRunID: 306, ChangeRequestNumber: 14}},
		{name: "merge request with job id", opts: CheckDetailsOptions{CheckRunID: 931, ChangeRequestNumber: 14}},
		{name: "pipeline id only", opts: CheckDetailsOptions{CheckRunID: 306}},
		{name: "merge request only", opts: CheckDetailsOptions{ChangeRequestNumber: 14}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			details, err := GetCheckDetails(t.Context(), "gitlab", repo, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if details["checkRunId"] != int64(306) || details["name"] != "Pipeline (feat/sample-change)" {
				t.Fatalf("identity: %+v", details)
			}
			if details["status"] != nil || details["conclusion"] != nil || details["output"] != nil {
				t.Fatalf("pipeline detail status fields: %+v", details)
			}
			if details["url"] != "https://gitlab.example.com/example-group/example-project/-/pipelines/306" {
				t.Fatalf("url: %v", details["url"])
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
			pipeline, ok := details["pipeline"].(map[string]any)
			if !ok {
				t.Fatalf("pipeline: %#v", details["pipeline"])
			}
			if pipeline["id"] != int64(306) || pipeline["status"] != "failed" ||
				pipeline["url"] != "https://gitlab.example.com/example-group/example-project/-/pipelines/306" ||
				pipeline["ref"] != "feat/sample-change" ||
				pipeline["sha"] != "85e734528c160941f997703c63563d2587736a3e" {
				t.Fatalf("pipeline payload: %+v", pipeline)
			}
			stages, ok := pipeline["stages"].([]map[string]any)
			if !ok || len(stages) != 2 {
				t.Fatalf("stages: %#v", pipeline["stages"])
			}
			if stages[0]["name"] != "test" || stages[0]["status"] != "failed" {
				t.Fatalf("test stage: %+v", stages[0])
			}
			testJobs, ok := stages[0]["jobs"].([]map[string]any)
			if !ok || len(testJobs) != 3 {
				t.Fatalf("test jobs: %#v", stages[0]["jobs"])
			}
			if testJobs[0]["id"] != int64(929) || testJobs[0]["name"] != "lint" ||
				testJobs[0]["stage"] != "test" || testJobs[0]["status"] != "success" ||
				testJobs[0]["allowFailure"] != false || testJobs[0]["durationSeconds"] != float64(12.3) {
				t.Fatalf("lint job: %+v", testJobs[0])
			}
			if testJobs[2]["id"] != int64(932) || testJobs[2]["status"] != "failed" ||
				testJobs[2]["allowFailure"] != true || testJobs[2]["durationSeconds"] != float64(5) {
				t.Fatalf("flaky job: %+v", testJobs[2])
			}
			if stages[1]["name"] != "deploy" || stages[1]["status"] != "skipped" {
				t.Fatalf("deploy stage: %+v", stages[1])
			}
			deployJobs, ok := stages[1]["jobs"].([]map[string]any)
			if !ok || len(deployJobs) != 1 || deployJobs[0]["durationSeconds"] != nil ||
				deployJobs[0]["url"] != "https://gitlab.example.com/example-group/example-project/-/jobs/933" {
				t.Fatalf("deploy jobs: %#v", stages[1]["jobs"])
			}
		})
	}
}

func TestGitLabCheckDetailsRejectsInvalidReferences(t *testing.T) {
	repo := forgefixture.Repo(t, "https://gitlab.com/example-group/example-project.git", "feature")

	t.Run("missing address", func(t *testing.T) {
		_, err := GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{})
		if err == nil || !strings.Contains(err.Error(), "require checkRunId or changeRequestNumber") {
			t.Fatalf("err = %v", err)
		}
		_, err = GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{WorkflowRunID: 9})
		if err == nil || !strings.Contains(err.Error(), "workflowRunId") {
			t.Fatalf("workflowRunId err = %v", err)
		}
	})

	t.Run("contradictory pipeline", func(t *testing.T) {
		forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: "ci get --merge-request 14 --with-job-details -F json", Stdout: `{"id":307,"status":"failed","jobs":[]}`},
			{Args: "ci get --pipeline-id 306 --with-job-details -F json", Stdout: `{"id":307,"status":"failed","jobs":[]}`},
		})
		_, err := GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{CheckRunID: 306, ChangeRequestNumber: 14})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("merge request err = %v", err)
		}
		_, err = GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{CheckRunID: 306})
		if err == nil || !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("pipeline err = %v", err)
		}
	})

	t.Run("merge request command failure keeps the reason", func(t *testing.T) {
		forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: "ci get --merge-request 999 --with-job-details -F json", Stderr: "404 Merge Request Not Found", Exit: 1},
		})
		_, err := GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{CheckRunID: 306, ChangeRequestNumber: 999})
		if err == nil || !strings.Contains(err.Error(), "404 Merge Request Not Found") || !strings.Contains(err.Error(), "#999") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("pipeline without status", func(t *testing.T) {
		forgefixture.Install(t, "glab", []forgefixture.Rule{
			{Args: "ci get --merge-request 77 --with-job-details -F json", Stdout: `{"id":306,"jobs":[]}`},
		})
		_, err := GetCheckDetails(t.Context(), "gitlab", repo, CheckDetailsOptions{CheckRunID: 306, ChangeRequestNumber: 77})
		if err == nil || !strings.Contains(err.Error(), "did not include a status") {
			t.Fatalf("err = %v", err)
		}
	})
}
