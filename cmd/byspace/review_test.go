package main_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func (f *worktreeFixture) checkout(kind, cwd string, fields record) record {
	f.Helper()
	if fields == nil {
		fields = record{}
	}
	fields["type"], fields["cwd"] = kind, cwd
	return rpc(f.T, f.c, fields, strings.TrimSuffix(kind, "request")+"response")
}
func TestReviewStatus(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "feature")
	f.write("app/example.txt", "two\n")
	s := f.checkout("checkout_status_request", filepath.ToSlash(f.root), nil)
	if s["isDirty"] != true || s["currentBranch"] != "feature" || s["repoRoot"] != f.root || s["hasConflicts"] != false || s["headShortSha"] != f.git("rev-parse", "--short", "HEAD") {
		t.Fatal(s)
	}
	t.Log(s)
	if other := f.checkout("checkout_status_request", t.TempDir(), nil); other["error"] == nil {
		t.Fatal(other)
	}
}
func TestReviewChanges(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "feature")
	f.write("app/example.txt", "two\n")
	f.git("commit", "-am", "update")
	f.write("app/notes.md", "new\n")
	f.write(".env", "private")
	for mode, want := range map[string]int{"base": 1, "uncommitted": 1, "all": 2} {
		d := f.checkout("checkout.diff.get.request", f.root, record{"compare": record{"mode": mode, "baseRef": "trunk"}})
		if d["error"] != nil || len(d["files"].([]any)) != want || strings.Contains(fmt.Sprint(d), "private") {
			t.Fatal(d)
		}
		t.Log(mode, d)
	}
}
func TestReviewStream(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.write("app/example.txt", "changed")
	r := f.checkout("diff.subscribe.request", f.root, record{"base": record{"kind": "rev", "rev": "HEAD"}, "head": record{"kind": "worktree"}})
	if r["error"] != nil {
		t.Fatal(r)
	}
	for i := 1; i <= 2; i++ {
		for _, op := range []byte{64, 65, 66} {
			kind, b, e := f.c.ReadMessage()
			if e != nil || kind != 2 || len(b) < 4 || b[0] != op || b[3] != byte(i) {
				t.Fatalf("%v %x", e, b)
			}
			if op == 65 && !strings.Contains(string(b), "changed") {
				t.Fatalf("%x", b)
			}
		}
		f.write("app/example.txt", "changed again")
	}
	send(t, f.c, record{"type": "session", "message": record{"type": "diff.unsubscribe.request", "subscriptionId": r["subscriptionId"]}})
}
func TestReviewPrompt(t *testing.T) {
	f := worktreeWithProvider(t, true)
	w := f.create(record{"kind": "directory", "path": f.root})
	line := record{"type": "add", "oldLineNumber": nil, "newLineNumber": 1, "content": "two"}
	attachment := record{"type": "review", "mimeType": "application/paseo-review", "cwd": filepath.ToSlash(f.root), "mode": "base", "baseRef": "trunk", "comments": []record{{"filePath": "app/example.txt", "side": "new", "lineNumber": 1, "body": "explain", "context": record{"hunkHeader": "@@ -1 +1 @@", "targetLine": line, "lines": []record{line}}}}}
	req := record{"type": "agent.create.request", "workspaceId": w["id"], "agentId": "21f332ae-77a7-4b22-bd19-780710628aa0", "config": record{"provider": "codex", "cwd": f.root, "modeId": "read-only"}, "initialPrompt": "review", "clientMessageId": "first", "attachments": []record{attachment, {"type": "forge_change_request", "mimeType": "application/paseo-forge-change-request", "forge": "gitlab", "number": 15, "title": "Demo", "url": "https://gitlab.com/demo/sample/-/merge_requests/15"}, {"type": "text", "mimeType": "text/plain", "text": "Workspace file: app/example.txt"}}}
	got := rpc(t, f.c, req, "agent.create.response")
	if got["error"] != nil || got["agent"].(record)["lastError"] != "Review received" {
		t.Fatal(got)
	}
	attachment["cwd"] = filepath.ToSlash(filepath.Join(f.root, "other"))
	req["agentId"] = "8a044a6a-fdcc-41b4-8510-b86bbcf59886"
	req["clientMessageId"] = "other"
	if other := rpc(t, f.c, req, "agent.create.response"); other["error"] != "Invalid attachment" || other["agent"] != nil {
		t.Fatal(other)
	}
}
func TestReviewMerge(t *testing.T) {
	f := newWorktreeFixture(t)
	f.git("config", "user.name", "Local")
	f.git("config", "user.email", "local@example.invalid")
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "topic")
	f.write("app/example.txt", "topic\n")
	if got := f.checkout("checkout_commit_request", f.root, record{"message": "Topic changes"}); got["success"] != true {
		t.Fatal(got)
	}
	if f.git("log", "-1", "--format=%s") != "Topic changes" {
		t.Fatal("missing commit")
	}
	if got := f.checkout("checkout_switch_branch_request", f.root, record{"branch": "trunk"}); got["success"] != true {
		t.Fatal(got)
	}
	f.write("app/example.txt", "trunk\n")
	f.git("commit", "-am", "diverge")
	f.git("switch", "topic")
	got := f.checkout("checkout_merge_from_base_request", f.root, record{"baseRef": "trunk"})
	if got["success"] != false || got["error"].(record)["code"] != "MERGE_CONFLICT" {
		t.Fatal(got)
	}
	s := f.checkout("checkout_status_request", filepath.ToSlash(f.root), nil)
	if s["hasConflicts"] != true || s["conflictedCount"] != float64(1) {
		t.Fatal(s)
	}
	t.Log(got, s)
}
func TestReviewHistory(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "topic")
	f.write("app/example.txt", "local")
	f.git("commit", "-am", "Local update")
	if got := f.checkout("branch_suggestions_request", f.root, record{"query": "tru", "refMode": "exact"}); fmt.Sprint(got["branches"]) != "[refs/heads/trunk]" {
		t.Fatal(got)
	}
	got := f.checkout("checkout.commits.list.request", f.root, nil)
	c := got["commits"].([]any)[0].(record)
	if c["subject"] != "Local update" || c["isOnRemote"] != false || c["files"].([]any)[0].(record)["path"] != "app/example.txt" {
		t.Fatal(got)
	}
	got = f.checkout("checkout.commits.file_diff.request", f.root, record{"sha": c["sha"], "path": "app/example.txt"})
	if got["file"].(record)["additions"] != float64(1) {
		t.Fatal(got)
	}
}

func (f *worktreeFixture) approveGit(cwd, remote, brand string, ops ...string) {
	data, _ := json.Marshal([]record{{"root": cwd, "remote": remote, "forge": brand, "operations": ops}})
	f.ok("daemon", "config", "set", "gitGrants", string(data))
}
func TestReviewForge(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "topic")
	f.git("remote", "add", "origin", "https://unknown.invalid/demo/repo.git")
	read := func() record { return f.checkout("checkout_pr_status_request", f.root, nil) }
	if out := read(); out["status"] != nil || out["forge"] == "github" || out["githubFeaturesEnabled"] != false {
		t.Fatal(out)
	}
	if runtime.GOOS == "windows" {
		t.Skip("Isolated POSIX CLI fixture")
	}
	// Install stand-ins only in the disposable daemon PATH.
	bin := filepath.Dir(f.home)
	for _, name := range []string{"gh", "glab", "tea"} {
		if e := os.WriteFile(filepath.Join(bin, name), []byte(`#!/bin/sh
case "$*" in
"api --hostname github.com repos/demo/repo/check-runs/7") echo '{"id":7,"head_sha":"abc","name":"unit","status":"completed","conclusion":"failure","output":{"summary":"Tests failed"}}' ;;
"api --hostname github.com repos/demo/repo/issues/8/comments?per_page=100") echo '[{"id":4,"user":{"login":"demo"},"body":"Check tests","created_at":"2026-03-01T00:00:00Z"}]' ;;
"api --hostname github.com repos/demo/repo/pulls/8/reviews?per_page=100"|"api --hostname github.com repos/demo/repo/pulls/8/comments?per_page=100") echo '[]' ;;
"login list -o json") echo '[{"name":"local","url":"https://gitea.com"},{"name":"test","url":"https://forgejo.invalid"}]' ;;
"pr list --repo github.com/demo/repo "*) echo '[{"number":8,"title":"Demo","url":"https://github.com/demo/repo/pull/8","state":"OPEN","baseRefName":"trunk","headRefName":"topic","headRefOid":"abc","mergeable":"MERGEABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://github.com/demo/repo/actions/runs/2/job/7"}]}]' ;;
"api --hostname gitlab.com projects/demo%2Frepo/merge_requests?"*) echo '[{"iid":8,"title":"Demo","web_url":"https://gitlab.com/demo/repo/-/merge_requests/8","state":"opened","source_branch":"topic","target_branch":"trunk","sha":"abc","head_pipeline":{"status":"success"}}]' ;;
"api --login "*" repos/demo/repo/pulls?"*) host=gitea.com; if [ "$3" = test ];then host=forgejo.invalid;fi; echo '[{"number":8,"title":"Demo","html_url":"https://'$host'/demo/repo/pulls/8","state":"open","base":{"ref":"trunk"},"head":{"ref":"topic","sha":"abc","repo":{"full_name":"demo/repo"}}}]' ;;
"api --login "*" repos/demo/repo/commits/abc/status") echo '{"statuses":[]}' ;;
*) exit 1 ;;
esac
`), 0700); e != nil {
			t.Fatal(e)
		}
	}
	f.ok("stop")
	f.env = append(f.env, "PATH="+bin+":"+filepath.Dir(mustGit(t)))
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	for brand, host := range map[string]string{"github": "github.com", "gitlab": "gitlab.com", "gitea": "gitea.com", "forgejo": "forgejo.invalid"} {
		remote := "https://" + host + "/demo/repo.git"
		f.git("remote", "set-url", "origin", remote)
		if out := read(); out["githubFeaturesEnabled"] != false || out["status"] != nil {
			t.Fatal(out)
		}
		f.approveGit(f.root, remote, brand, "read")
		got := read()
		t.Log(got)
		want := map[string]string{"github": "failure", "gitlab": "success", "gitea": "none", "forgejo": "none"}[brand]
		if got["forge"] != brand || got["authState"] != "authenticated" || got["status"].(record)["checksStatus"] != want {
			t.Fatal(got)
		}
		if brand == "github" {
			detail := f.checkout("checkout.forge.get_check_details.request", f.root, record{"repoOwner": "demo", "repoName": "repo", "checkRunId": 7})
			if detail["success"] != true || detail["details"].(record)["output"].(record)["summary"] != "Tests failed" {
				t.Fatal(detail)
			}
			other := f.checkout("checkout.forge.get_check_details.request", f.root, record{"repoOwner": "wrong", "repoName": "repo", "checkRunId": 7})
			if other["success"] != false || other["details"] != nil {
				t.Fatal(other)
			}
			activity := f.checkout("pull_request_timeline_request", f.root, record{"repoOwner": "demo", "repoName": "repo", "prNumber": 8})
			if activity["error"] != nil || activity["items"].([]any)[0].(record)["body"] != "Check tests" {
				t.Fatal(activity)
			}
		}
		if req := f.checkout("checkout_pr_merge_request", f.root, record{"mergeMethod": "merge"}); req["success"] != false {
			t.Fatal(req)
		}
	}
}
func mustGit(t *testing.T) string {
	p, e := exec.LookPath("git")
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestReviewAutoArchive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("isolated POSIX forge fixture")
	}
	f := newWorktreeFixture(t)
	remote := "https://github.com/demo/repo.git"
	f.git("remote", "add", "origin", remote)
	w := f.create(record{"kind": "worktree", "cwd": f.root, "action": "branch-off", "branchName": "topic", "refName": "trunk", "worktreeSlug": "review"})
	dir := w["workspaceDirectory"].(string)
	bin := filepath.Dir(f.home)
	f.ok("stop")
	f.env = append(f.env, "PATH="+bin+":"+filepath.Dir(mustGit(t)))
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	f.approveGit(dir, remote, "github", "read", "archive")
	read := func(check, sha string) {
		body := fmt.Sprintf(`[{"number":8,"title":"Demo","url":"https://github.com/demo/repo/pull/8","state":"MERGED","baseRefName":"trunk","headRefName":"topic","headRefOid":"%s","isCrossRepository":false,"statusCheckRollup":%s}]`, sha, check)
		if e := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho '"+body+"'\n"), 0700); e != nil {
			t.Fatal(e)
		}
		out := f.checkout("checkout_pr_status_request", dir, nil)
		if out["authState"] != "authenticated" {
			t.Fatal(out)
		}
	}
	ok := `[{"name":"tests","conclusion":"SUCCESS","status":"COMPLETED"}]`
	head := f.git("rev-parse", "HEAD")
	read(ok, head)
	r := rpc(t, f.c, record{"type": "set_daemon_config_request", "config": record{"autoArchiveAfterMerge": true}}, "set_daemon_config_response")
	if r["config"].(record)["autoArchiveAfterMerge"] != true {
		t.Fatal(r)
	}
	read("[]", head)
	read(ok, "deadbeef")
	read(`[{"name":"tests","conclusion":"FAILURE"}]`, head)
	if _, e := os.Stat(dir); e != nil {
		t.Fatal(e)
	}
	read(ok, head)
	for range 50 {
		if _, e := os.Stat(dir); os.IsNotExist(e) {
			t.Log("archived verified merge", w["id"])
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("clean merged worktree not archived")
}
func TestReviewAuthorizedForgeActions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "topic")
	remote := "https://github.com/demo/repo.git"
	f.git("remote", "add", "origin", remote)
	bin := filepath.Dir(f.home)
	head := f.git("rev-parse", "HEAD")
	script := fmt.Sprintf(`#!/bin/sh
case "$*" in
"pr list --repo github.com/demo/repo "*)
 if [ -e "$HOME/created" ];then
 echo '[{"number":8,"title":"Demo","url":"https://github.com/demo/repo/pull/8","state":"OPEN","baseRefName":"trunk","headRefName":"topic","headRefOid":"%s","isCrossRepository":false,"mergeable":"MERGEABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"SUCCESS"}]}]'
 else echo '[]';fi;;
"pr create --repo github.com/demo/repo --head topic --base trunk --title Demo --body Details") echo ok > "$HOME/created";echo https://github.com/demo/repo/pull/8;;
"pr merge 8 --repo github.com/demo/repo --squash --match-head-commit %s") exit 0;;
*) exit 1;;
esac
`, head, head)
	if e := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	f.ok("stop")
	f.env = append(f.env, "PATH="+bin+":"+filepath.Dir(mustGit(t)))
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	f.approveGit(f.root, remote, "github", "read", "create", "merge")
	got := f.checkout("checkout_pr_create_request", f.root, record{"title": "Demo", "body": "Details", "baseRef": "trunk"})
	if got["number"] != float64(8) || got["error"] != nil {
		t.Fatal(got)
	}
	got = f.checkout("checkout_pr_merge_request", f.root, record{"mergeMethod": "squash"})
	if got["success"] != true {
		t.Fatal(got)
	}
}
func TestReviewSync(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	f.git("switch", "-c", "topic")
	remote := filepath.Join(t.TempDir(), "origin.git")
	f.git("init", "--bare", "--template=", "-b", "trunk", remote)
	f.git("remote", "add", "origin", remote)
	if got := f.checkout("checkout_push_request", f.root, nil); got["success"] != false {
		t.Fatal(got)
	}
	f.approveGit(f.root, remote, "", "fetch", "push")
	if got := f.checkout("checkout_push_request", f.root, nil); got["success"] != true {
		t.Fatal(got)
	}
	if f.git("--git-dir", remote, "rev-parse", "topic") != f.git("rev-parse", "HEAD") {
		t.Fatal("remote HEAD mismatch")
	}
	f.write("app/example.txt", "sync")
	f.git("commit", "-am", "sync")
	if got := f.checkout("checkout.sync.request", f.root, nil); got["success"] != true {
		t.Fatal(got)
	}
	if f.git("--git-dir", remote, "rev-parse", "topic") != f.git("rev-parse", "HEAD") {
		t.Fatal("push missing")
	}
	f.git("remote", "set-url", "origin", t.TempDir())
	if got := f.checkout("checkout.fetch.request", f.root, nil); got["success"] != false {
		t.Fatal(got)
	}
}

func TestReviewRefreshDoesNotBlock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	remote := "https://github.com/demo/repo.git"
	f.git("remote", "add", "origin", remote)
	bin := filepath.Dir(f.home)
	if e := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho waiting > \"$HOME/waiting\"\nwhile [ ! -e \"$HOME/release\" ];do /bin/sleep 0.05;done\necho '[]'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	f.ok("stop")
	f.env = append(f.env, "PATH="+bin+":"+filepath.Dir(mustGit(t)))
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	f.approveGit(f.root, remote, "github", "read")
	rpc(t, f.c, record{"type": "session.events.set_subscription.request", "events": []string{"checkout_status_update"}}, "session.events.set_subscription.response")
	send(t, f.c, record{"type": "session", "message": record{"type": "checkout.refresh.request", "cwd": f.root, "requestId": "refresh"}})
	for i := 0; ; i++ {
		if _, e := os.Stat(filepath.Join(bin, "waiting")); e == nil {
			break
		}
		if i >= 75 {
			t.Fatal("refresh did not read forge")
		}
		time.Sleep(40 * time.Millisecond)
	}
	f.write("new.txt", "live")
	f.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	d := f.checkout("checkout.diff.get.request", f.root, record{"compare": record{"mode": "uncommitted"}})
	if !strings.Contains(fmt.Sprint(d), "live") {
		t.Fatal(d)
	}
	if e := os.WriteFile(filepath.Join(bin, "release"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		m := receive(t, f.c)["message"].(record)
		switch m["type"] {
		case "checkout_status_update":
			if m["payload"].(record)["prStatus"].(record)["authState"] != "authenticated" {
				t.Fatal(m)
			}
		case "checkout.refresh.response":
			if m["payload"].(record)["success"] != true {
				t.Fatal(m)
			}
		default:
			t.Fatal(m)
		}
	}
}
func TestReviewBoundaries(t *testing.T) {
	f := newWorktreeFixture(t)
	f.create(record{"kind": "directory", "path": f.root})
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("unselected content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(f.root, "linked.txt")); err != nil {
		t.Skip(err)
	}
	f.write("blob.bin", "\x00\x01\x02")
	f.write("large.txt", strings.Repeat("x", 600<<10))
	d := f.checkout("checkout.diff.get.request", f.root, record{"compare": record{"mode": "uncommitted"}})
	if strings.Contains(fmt.Sprint(d), "unselected content") || d["diffTooLarge"] != true || len(d["files"].([]any)) != 2 {
		t.Fatal(d)
	}
	if d["files"].([]any)[0].(record)["status"] != "binary" {
		t.Fatal(d)
	}
}
func TestReviewProjectBase(t *testing.T) {
	f := newWorktreeFixture(t)
	rpc(t, f.c, record{"type": "project.add.request", "cwd": f.root}, "project.add.response")
	refs := f.checkout("branch_suggestions_request", f.root, record{"refMode": "exact"})
	if fmt.Sprint(refs["branches"]) != "[refs/heads/trunk]" {
		t.Fatal(refs)
	}
	w := f.create(record{"kind": "worktree", "cwd": f.root, "action": "branch-off", "branchName": "topic", "worktreeSlug": "base"})
	dir := w["workspaceDirectory"].(string)
	f.git("-C", dir, "commit", "--allow-empty", "-m", "topic")
	got := f.checkout("checkout_status_request", dir, nil)
	if got["comparisonBaseRef"] != "refs/heads/trunk" || got["aheadBehind"].(record)["ahead"] != float64(1) {
		t.Fatal(got)
	}
}
