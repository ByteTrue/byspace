package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCheckoutStatusValidatesOriginalDirectory(t *testing.T) {
	r, git, _ := localReviewFixture(t)
	other, _, _ := localReviewFixture(t)
	a := ordinaryStore(t)
	sub := filepath.Join(r.Cwd, "nested")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	r.Type = "checkout_status_request"
	r.Cwd = sub
	row := a.readCheckout(r, nil)
	if row["currentBranch"] != "main" || row["worktreeRelativeCwd"] != "nested" || row["isDirty"] != false {
		t.Fatal(row)
	}
	git("config", "core.worktree", filepath.ToSlash(other.Cwd))
	if dir, err := repository(sub); err == nil {
		t.Fatalf("unexpected repository %s", dir)
	}
	row = a.readCheckout(r, nil)
	if row["isGit"] != false || object(row["error"])["code"] != "NOT_ALLOWED" {
		t.Fatal(row)
	}
}

func TestCheckoutStatusHeadTransitions(t *testing.T) {
	r, git, _ := localReviewFixture(t)
	a := ordinaryStore(t)
	read := func() result {
		row := result{}
		a.checkoutStatus(r.Cwd, row)
		return row
	}
	git("remote", "add", "origin", "https://example.invalid/test.git")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	git("branch", "--set-upstream-to=origin/main", "main")
	git("commit", "--allow-empty", "-m", "ahead")
	row := read()
	if row["currentBranch"] != "main" || row["upstreamState"] != "tracked" || row["aheadOfOrigin"] != 1 || row["defaultBaseRef"] != "refs/remotes/origin/main" || object(row["aheadBehind"])["ahead"] != 1 {
		t.Fatal(row)
	}
	git("switch", "--detach", "HEAD")
	if row = read(); row["currentBranch"] != nil || row["headShortSha"] == nil || row["upstreamRef"] != nil {
		t.Fatal(row)
	}
	git("switch", "--orphan", "empty")
	if row = read(); row["currentBranch"] != nil || row["headShortSha"] != nil {
		t.Fatal(row)
	}
}

func TestCheckoutStatusRenameAndRemotes(t *testing.T) {
	r, git, write := localReviewFixture(t)
	write("UU old.txt", "tracked\n")
	git("add", "UU old.txt")
	git("commit", "-m", "track a conflict-like filename")
	git("switch", "-c", "Team.A")
	git("config", "remote.origin.url", "https://example.invalid/fixture.git")
	git("config", "remote.pushDefault", "fallback")
	git("config", "branch.Team.A.remote", "incoming")
	git("config", "branch.team.a.remote", "wrong")
	git("config", "branch.Team.A.pushRemote", "outgoing")
	git("mv", "UU old.txt", "new.txt")
	a := ordinaryStore(t)
	row := result{}
	a.checkoutStatus(r.Cwd, row)
	if row["isDirty"] != true || row["conflictedCount"] != 0 || row["hasConflicts"] != false {
		t.Errorf("rename source mistaken for a conflict: %v", row)
	}
	if row["pullRemote"] != "incoming" || row["pushRemote"] != "outgoing" || row["remoteUrl"] != "https://example.invalid/fixture.git" {
		t.Fatal("wrong remote selection", row)
	}
	git("config", "--unset", "branch.Team.A.pushRemote")
	git("config", "remote.origin.url", "https://user@example.invalid/fixture.git")
	row = result{}
	a.checkoutStatus(r.Cwd, row)
	if row["pushRemote"] != "fallback" || row["hasRemote"] != true || row["remoteUrl"] != nil {
		t.Fatal("incorrect push fallback or URL disclosure")
	}
}

func TestCheckoutReadsLeaveSessionAvailable(t *testing.T) {
	a := ordinaryStore(t)
	a.data.Accounts = []account{{ID: "owner", Permissions: []string{"workspace.read"}}}
	p := &peer{private: true, account: "owner", queue: make(chan outbound, 2)}
	a.peers = map[*peer]bool{p: true}
	for _, kind := range []string{"checkout_status_request", "checkout.diff.get.request", "checkout.commits.list.request"} {
		a.mu.Lock()
		handled := a.checkoutFrame(p, []byte(`{"type":"`+kind+`","requestId":"local","cwd":"missing"}`))
		pending := p.checkoutReads
		a.mu.Unlock()
		if !handled || pending != 1 {
			t.Fatal(kind, "must schedule a bounded read off the socket reader")
		}
		select {
		case m := <-p.queue:
			msg := object(m.frame["message"])
			if msg["type"] != strings.TrimSuffix(kind, "request")+"response" || object(msg["payload"])["requestId"] != "local" {
				t.Fatal(msg)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no local response", kind)
		}
	}
}

func localReviewFixture(t *testing.T) (checkoutRequest, func(...string) string, func(string, string)) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		v, e := localGit(dir, "", args...)
		if e != nil {
			t.Fatal(args, e)
		}
		return v
	}
	write := func(name, body string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	git("init", "-b", "main")
	git("config", "--local", "user.name", "Fixture")
	git("config", "--local", "user.email", "test@example.invalid")
	write("a.txt", "one\n")
	git("add", "a.txt")
	git("commit", "-m", "first")
	r := checkoutRequest{Cwd: dir}
	r.Compare.Mode = "uncommitted"
	return r, git, write
}

func TestOwnerCommitUsesHostGitIdentity(t *testing.T) {
	r, git, write := localReviewFixture(t)
	r.Type = "checkout_commit_request"
	config := filepath.Join(t.TempDir(), "host.gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	git("config", "--file", config, "user.name", "Windows Host")
	git("config", "--file", config, "user.email", "host@example.invalid")
	git("config", "--file", config, "commit.gpgSign", "true")
	git("config", "--unset", "user.name")
	git("config", "--unset", "user.email")
	write("a.txt", "first edit\n")
	if out := checkoutAction(r, nil); out["success"] == true || git("diff", "--cached", "--name-only") != "" {
		t.Fatal("non-owner must not borrow host identity", out)
	}
	r.owner = true
	if out := checkoutAction(r, nil); out["success"] != true {
		t.Fatal(out)
	}
	if got := git("log", "-1", "--format=%an <%ae>"); got != "Windows Host <host@example.invalid>" {
		t.Fatal(got)
	}
	git("config", "--local", "user.name", "Repository")
	write("a.txt", "second edit\n")
	if out := checkoutAction(r, nil); out["success"] != true {
		t.Fatal(out)
	}
	if got := git("log", "-1", "--format=%an <%ae>"); got != "Repository <host@example.invalid>" {
		t.Fatal(got)
	}
	if gitValue(r.Cwd, "config", "--local", "user.email") != "" {
		t.Fatal("global setting persisted in repository")
	}
}

func TestLocalReviewCommit(t *testing.T) {
	r, git, write := localReviewFixture(t)
	r.Type = "checkout_commit_request"
	write("a.txt", "after\n")
	if out := checkoutAction(r, nil); out["success"] != true || git("log", "-1", "--format=%s") != "Update files" {
		t.Fatal(out)
	}
	write(".env", "fixture\n")
	if out := checkoutAction(r, nil); out["success"] == true {
		t.Fatal("sensitive path accepted")
	}
	git("config", "--local", "--unset", "user.email")
	if err := os.Remove(filepath.Join(r.Cwd, ".env")); err != nil {
		t.Fatal(err)
	}
	write("a.txt", "later\n")
	if out := checkoutAction(r, nil); out["success"] == true || git("diff", "--cached", "--name-only") != "" {
		t.Fatal(out)
	}
}

func TestLocalReviewChanges(t *testing.T) {
	r, _, write := localReviewFixture(t)
	long := strings.Repeat(strings.Repeat("x", 1023)+"\n", 600)
	write("a.txt", long)
	write("b.svg", "<svg/>\n")
	write("c.txt", "form\ffeed\n")
	write("d.txt", "bad\x00bytes")
	write("e.txt", long)
	for i := 0; i < 301; i++ {
		write("note"+strconv.Itoa(i)+".txt", "line\n")
	}
	d := reviewDiff(r, nil)
	if len(d.Files) != 306 || d.Large {
		t.Errorf("count=%d large=%v error=%v", len(d.Files), d.Large, d.Error)
	}
	for _, f := range d.Files {
		expected := 1
		switch f["path"] {
		case "a.txt", "e.txt":
			expected = 600
		case "d.txt":
			if f["status"] != "binary" {
				t.Error("NUL")
			}
			continue
		}
		if f["status"] != "ok" || f["additions"] != expected {
			t.Errorf("%s %s +%d", f["path"], f["status"], f["additions"])
		}
	}
	if kind, _ := classify("c.txt", []byte("form\ffeed\n")); kind != "text" {
		t.Error(kind)
	}
}

func TestLocalReviewHistory(t *testing.T) {
	r, git, write := localReviewFixture(t)
	r.Type = "checkout.commits.list.request"
	r.Compare.Mode = ""
	for i := 0; i < 11; i++ {
		git("commit", "--allow-empty", "-m", "base")
	}
	git("switch", "-c", "topic")
	git("mv", "a.txt", "moved.txt")
	git("commit", "-m", "rename")
	write("moved.txt", "edited\n")
	git("commit", "-am", "edit")
	out := new(access).checkoutHistory(r, nil)
	rows := out["commits"].([]result)
	if len(rows) != 12 || out["baseRef"] != "main" {
		t.Fatalf("got %d base=%v err=%v", len(rows), out["baseRef"], out["error"])
	}
	for i, c := range rows {
		if c["isOnBase"] != (i >= 2) || c["isOnRemote"] != false {
			t.Fatal(c)
		}
	}
	for i, status := range []string{"modified", "renamed"} {
		files := rows[i]["files"].([]result)
		if len(files) != 1 || files[0]["status"] != status || files[0]["path"] != "moved.txt" {
			t.Fatal(files)
		}
	}
	r.Type = "checkout.commits.file_diff.request"
	r.Path = "moved.txt"
	r.Sha = str(rows[0]["sha"])
	if file, ok := new(access).checkoutHistory(r, nil)["file"].(result); !ok || file["additions"] != 1 || file["deletions"] != 1 {
		t.Fatal(file)
	}
}

func TestLocalReviewDiscard(t *testing.T) {
	r, git, write := localReviewFixture(t)
	write("staged.txt", "new file\n")
	git("add", "staged.txt")
	write("keep.txt", "keep\n")
	r.Type = "checkout.discard_changes.request"
	r.Paths = []string{"staged.txt"}
	if out := checkoutAction(r, nil); out["success"] != true || git("status", "--porcelain") != "?? keep.txt" {
		t.Fatal(out)
	}
}

func TestLocalReviewReplacement(t *testing.T) {
	r, git, write := localReviewFixture(t)
	write("a.txt", "common\none\nend\n")
	git("commit", "-am", "shared lines")
	git("rm", "a.txt")
	write("a.txt", "common\nnew\nend\n")
	d := reviewDiff(r, nil)
	if len(d.Files) != 1 || d.Files[0]["isDeleted"] != false || d.Files[0]["additions"] != 1 || d.Files[0]["deletions"] != 1 {
		t.Fatal(d)
	}
}

func TestLocalReviewOverflow(t *testing.T) {
	r, _, write := localReviewFixture(t)
	for i := 0; i <= reviewFileLimit; i++ {
		write("note"+strconv.Itoa(i)+".md", "x")
	}
	d := reviewDiff(r, nil)
	if !d.Large || d.Error == nil || len(d.Files) != 0 {
		t.Fatal(len(d.Files), d.Error)
	}
}

func TestLocalReviewBranchRange(t *testing.T) {
	r, git, _ := localReviewFixture(t)
	r.Type = "checkout.commits.list.request"
	r.Compare.Mode = ""
	fork := git("rev-parse", "HEAD")
	git("switch", "-c", "topic")
	for i := 0; i < 101; i++ {
		git("commit", "--allow-empty", "-m", "topic "+strconv.Itoa(i))
	}
	git("switch", "main")
	git("commit", "--allow-empty", "-m", "advanced main")
	git("switch", "topic")
	out := new(access).checkoutHistory(r, nil)
	rows := out["commits"].([]result)
	if len(rows) != 102 || rows[0]["subject"] != "topic 100" || rows[100]["isOnBase"] != false || rows[101]["sha"] != fork || rows[101]["isOnBase"] != true {
		t.Fatal(len(rows), out["error"])
	}
}
