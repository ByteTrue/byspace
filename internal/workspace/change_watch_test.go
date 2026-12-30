package workspace

import "testing"

func TestObserveChangeGitea(t *testing.T) {
	const url = "https://gitea.example.com/acme/app/pulls/7"
	stubForge(t, "tea", `#!/bin/sh
case "$*" in
  "api repos/acme/app/pulls/7") echo '{"number":7,"html_url":"`+url+`","state":"open","head":{"sha":"abc123","ref":"feature"}}' ;;
  "pr 7 -o json") echo '{"index":7,"url":"`+url+`","headSha":"abc123"}' ;;
  "api repos/acme/app/commits/abc123/status") echo '{"statuses":[{"id":7,"status":"failure","context":"unit"}]}' ;;
  "api repos/acme/app/actions/tasks?limit=50&page=1") echo '{"workflow_runs":[]}' ;;
  "api repos/acme/app/issues/7/comments?page=1&limit=50") echo '[{"id":42,"body":"fixture"}]' ;;
  "api repos/acme/app/pulls/7/reviews?page=1&limit=50") echo '[]' ;;
  *) exit 1 ;;
esac
`)
	verifyChangeObservation(t, giteaTestRepo(t), url)
}

func TestObserveChangeGitLab(t *testing.T) {
	const url = "https://gitlab.com/acme/repo/-/merge_requests/7"
	stubForge(t, "glab", `#!/bin/sh
case "$*" in
  "mr view 7 -F json") echo '{"iid":7,"web_url":"`+url+`","state":"opened","sha":"abc123","references":{"full":"acme/repo!7"},"head_pipeline":{"id":11,"status":"failed"}}' ;;
  "ci get --merge-request 7 --with-job-details -F json") echo '{"id":11,"status":"failed","jobs":[{"id":1,"name":"unit","status":"failed"}]}' ;;
  "api projects/acme%2Frepo/merge_requests/7/discussions?per_page=100") echo '[{"id":"thread","individual_note":true,"notes":[{"id":42,"body":"fixture"}]}]' ;;
  *) exit 1 ;;
esac
`)
	verifyChangeObservation(t, gitlabRepo(t), url)
}

func verifyChangeObservation(t *testing.T, cwd, url string) {
	t.Helper()
	got, err := ObserveChange(t.Context(), cwd, url, 7)
	if err != nil || got.State != "open" || got.Head != "abc123" || got.Checks != "failure" || len(got.Failed) != 1 || got.Failed[0] != "unit" || len(got.Activity["comment 42"]) != 64 {
		t.Fatalf("observation = %+v, error = %v", got, err)
	}
	if _, err := ObserveChange(t.Context(), cwd, url+"0", 7); err == nil {
		t.Fatal("accepted mismatched change URL")
	}
}
