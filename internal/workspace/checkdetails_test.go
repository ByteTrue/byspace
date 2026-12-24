package workspace

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
)

// The check run alone says "this failed"; the annotations say what broke, which is the only
// thing the user can act on.
func TestCheckDetailsIncludesAnnotations(t *testing.T) {
	dir := t.TempDir()
	forgefixture.Install(t, "gh", []forgefixture.Rule{
		{Args: "api repos/{owner}/{repo}/check-runs/42", Stdout: `{"id":42,"name":"build","status":"completed","conclusion":"failure","html_url":"https://gh/1","details_url":"https://gh/2","output":{"title":"Build failed","summary":"see annotation"},"check_suite":{"workflow_run_id":77}}`},
		{Args: "api --method GET repos/{owner}/{repo}/check-runs/42/annotations -f per_page=20", Stdout: `[{"path":"src/a.ts","start_line":3,"end_line":3,"annotation_level":"failure","message":"expected 2 got 3","title":"assert"}]`},
		{Args: "api --method GET repos/{owner}/{repo}/actions/runs/77/jobs -f per_page=100", Stdout: `{"jobs":[]}`},
	})

	details, err := GetCheckDetails(t.Context(), "github", dir, CheckDetailsOptions{CheckRunID: 42})
	if err != nil {
		t.Fatal(err)
	}
	if details["checkRunId"] != 42 || details["name"] != "build" {
		t.Fatalf("identity: %+v", details)
	}
	if details["conclusion"] != "failure" {
		t.Fatalf("conclusion: %v", details["conclusion"])
	}
	if details["workflowRunId"] != int64(77) {
		t.Fatalf("workflowRunId: %v", details["workflowRunId"])
	}
	output, ok := details["output"].(map[string]any)
	if !ok || output["title"] != "Build failed" {
		t.Fatalf("output: %+v", details["output"])
	}
	annotations, ok := details["annotations"].([]map[string]any)
	if !ok || len(annotations) != 1 {
		t.Fatalf("annotations: %+v", details["annotations"])
	}
	if annotations[0]["message"] != "expected 2 got 3" || annotations[0]["annotationLevel"] != "failure" {
		t.Fatalf("annotation: %+v", annotations[0])
	}
}

// An unknown forge has no check adapter; saying so beats returning an empty object the UI shows
// as "no details".
func TestCheckDetailsRejectsUnknownForgeAndMissingID(t *testing.T) {
	if _, err := GetCheckDetails(t.Context(), "bitbucket", t.TempDir(), CheckDetailsOptions{CheckRunID: 1}); err == nil {
		t.Fatal("expected an error for an unsupported forge")
	}
	if _, err := GetCheckDetails(t.Context(), "github", t.TempDir(), CheckDetailsOptions{}); err == nil {
		t.Fatal("expected an error for a missing check run id")
	}
}
