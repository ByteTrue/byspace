package workspace

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Both reads report the reviewed SHA. Only the receiving forge sees the
// concurrent commit, just as when a second contributor pushes during dispatch.
func TestGiteaMergeHeadAdvancesAtWrite(t *testing.T) {
	repo := giteaTestRepo(t)
	head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REVIEWED", strings.TrimSpace(string(head)))
	result := t.TempDir() + "/effect"
	t.Setenv("EFFECT", result)
	stubForge(t, "tea", `#!/bin/sh
set -eu
project='{"id":1,"full_name":"acme/app","html_url":"https://gitea.example.com/acme/app","permissions":{"push":true},"allow_squash_merge":true}'
pr='{"number":7,"title":"Fix","state":"open","merged":false,"mergeable":true,"html_url":"https://gitea.example.com/acme/app/pulls/7","head":{"ref":"feature","sha":"'${REVIEWED}'","repo":'${project}'},"base":{"ref":"main","repo":'${project}'}}'
case "$*" in
 "login list -o json") echo '[{"name":"work","url":"https://gitea.example.com"}]' ;;
 "api --login work --include version") echo 'HTTP/2.0 200 OK' >&2; echo '{"version":"1.24.7"}' ;;
 "api --login work repos/acme/app") echo "$project" ;;
 "api --login work repos/acme/app/pulls?state=open&limit=50&page=1") echo "[$pr]" ;;
 "api --login work repos/acme/app/pulls/7") echo "$pr" ;;
 "pr merge "*|*"POST "*"repos/acme/app/pulls/7/merge")
    remote=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    expected=$remote
    for field in "$@"; do
      case "$field" in head_commit_id=*) expected=${field#*=} ;; esac
    done
    if [ "$remote" != "$expected" ]; then
      echo "refused $expected" >>"$EFFECT"
      echo 'HTTP/2.0 409 Conflict' >&2
      exit 0
    fi
    echo "merged $remote" >>"$EFFECT"
    echo 'HTTP/2.0 200 OK' >&2 ;;
 *) exit 1 ;;
esac
`)
	err = MergePR(t.Context(), repo, "squash")
	effect, readErr := os.ReadFile(result)
	if readErr != nil || string(effect) != "refused "+string(head) || err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("forge effect %q, read %v, merge %v", effect, readErr, err)
	}
}
