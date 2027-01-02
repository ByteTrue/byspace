package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type worktreeFixture struct {
	*fixture
	addr, root string
	c          *websocket.Conn
}

func (f *worktreeFixture) git(args ...string) string {
	f.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Example", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = f.root
	cmd.Env = f.env
	b, err := cmd.CombinedOutput()
	if err != nil {
		f.Fatalf("git %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}
func (f *worktreeFixture) write(file, body string) {
	f.Helper()
	path := filepath.Join(f.root, file)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		f.Fatal(err)
	}
}
func newWorktreeFixture(t *testing.T) *worktreeFixture {
	return worktreeWithProvider(t, false)
}
func worktreeWithProvider(t *testing.T, withCodex bool) *worktreeFixture {
	path, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	f := &worktreeFixture{fixture: isolated(t), root: t.TempDir()}
	binDir := filepath.Dir(path)
	if withCodex {
		root := filepath.Dir(f.home)
		name := "codex"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if b, err := exec.Command("go", "build", "-o", filepath.Join(root, name), "./testdata/codex").CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		binDir = root + string(os.PathListSeparator) + binDir
	}
	f.env = append(f.env, "PATH="+binDir, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0")
	f.git("init", "--template=", "-b", "trunk")
	f.write("app/example.txt", "one")
	f.git("add", ".")
	f.git("commit", "-m", "initial")
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.addr = f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	f.c = f.connect()
	return f
}
func (f *worktreeFixture) connect() *websocket.Conn {
	c, _ := invited(f.T, f.addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	return c
}
func (f *worktreeFixture) create(source record) record {
	f.Helper()
	reply := rpc(f.T, f.c, record{"type": "workspace.create.request", "source": source}, "workspace.create.response")
	if reply["error"] != nil {
		f.Fatal(reply)
	}
	return reply["workspace"].(record)
}
func TestWorkspaceDirectoryAlias(t *testing.T) {
	f := newWorktreeFixture(t)
	alias := filepath.Join(t.TempDir(), "linked checkout")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, f.root).CombinedOutput(); err != nil {
			t.Fatalf("create junction: %v %s", err, out)
		}
	} else if err := os.Symlink(f.root, alias); err != nil {
		t.Fatal(err)
	}
	p := rpc(t, f.c, record{"type": "project.add.request", "cwd": alias}, "project.add.response")["project"].(record)
	w := f.create(record{"kind": "directory", "path": alias})
	if p["projectRootPath"] != f.root || w["workspaceDirectory"] != f.root || w["projectId"] != p["projectId"] {
		t.Fatal(p, w)
	}
	opened := rpc(t, f.c, record{"type": "open_project_request", "cwd": alias}, "open_project_response")
	if opened["workspace"].(record)["id"] != w["id"] {
		t.Fatal(opened)
	}
	term := f.ok("terminal", "create", "--cwd", alias)
	id := term["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	listed := f.ok("terminal", "ls", "--cwd", alias)["terminals"].([]any)
	if len(listed) != 1 || listed[0].(record)["id"] != id {
		t.Errorf("terminal not found by alias: %v", listed)
	}
	f.ok("terminal", "send-keys", id, "exit", "Enter")
	deadline := time.Now().Add(5 * time.Second)
	for len(f.ok("terminal", "ls", "--workspace", w["id"].(string))["terminals"].([]any)) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("terminal remained listed after exit")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if term["cwd"] != f.root || term["workspaceId"] != w["id"] {
		t.Fatal(term)
	}
	f.ok("script", "ls", "--cwd", alias)
	if trees := f.ok("worktree", "ls", "--cwd", alias); trees["cwd"] != f.root {
		t.Fatal(trees)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	read := record{"type": "file_explorer_request", "cwd": f.root, "mode": "file", "path": "app/example.txt"}
	if got := rpc(t, f.c, read, "file_explorer_response"); got["error"] != nil || got["file"].(record)["content"] != "one" {
		t.Fatal(got)
	}
	f.write("app/example.txt", "changed\n")
	diff := f.checkout("checkout.diff.get.request", f.root, record{"compare": record{"mode": "uncommitted"}})
	if diff["error"] != nil || len(diff["files"].([]any)) != 1 {
		t.Fatal(diff)
	}
}

func TestWorktreeBranchOff(t *testing.T) {
	f := newWorktreeFixture(t)
	app := filepath.Join(f.root, "app")
	p := rpc(t, f.c, record{"type": "project.add.request", "cwd": app}, "project.add.response")["project"].(record)
	w := f.create(record{"kind": "worktree", "projectId": p["projectId"], "action": "branch-off", "refName": "refs/heads/trunk", "branchName": "topic/one", "worktreeSlug": "topic"})
	dir := w["workspaceDirectory"].(string)
	if w["workspaceKind"] != "worktree" || w["projectId"] != p["projectId"] || filepath.Base(dir) != "app" || filepath.Base(filepath.Dir(dir)) != "topic" || f.git("-C", dir, "branch", "--show-current") != "topic/one" || w["gitRuntime"].(record)["currentBranch"] != "topic/one" {
		t.Fatal(w)
	}
	t.Log(w, f.git("worktree", "list"))
}

func TestWorktreeCheckout(t *testing.T) {
	f := newWorktreeFixture(t)
	f.git("update-ref", "refs/remotes/origin/trunk", "HEAD")
	f.git("branch", "feature/demo")
	f.write("app/example.txt", "two")
	f.git("commit", "-am", "second")
	remote := f.create(record{"kind": "worktree", "cwd": f.root, "refName": "trunk", "worktreeSlug": "remote"})
	if f.git("-C", remote["workspaceDirectory"].(string), "show", "HEAD:app/example.txt") != "one" {
		t.Fatal(remote)
	}
	req := record{"kind": "worktree", "action": "checkout", "cwd": f.root, "refName": "feature/demo", "worktreeSlug": "topic"}
	first, second := f.create(req), f.create(req)
	if first["branch"] != "feature/demo" || second["branch"] != "feature/demo-1" || filepath.Base(second["workspaceDirectory"].(string)) != "topic-1" {
		t.Fatal(first, second)
	}
	for _, src := range []record{{"kind": "worktree", "cwd": f.root, "action": "checkout"}, {"kind": "worktree", "cwd": f.root, "checkoutSource": record{"kind": "change_request", "number": 1}}, {"kind": "worktree", "cwd": f.root, "worktreeSlug": "../bad"}} {
		if r := rpc(t, f.c, record{"type": "workspace.create.request", "source": src}, "workspace.create.response"); r["error"] == nil || r["workspace"] != nil {
			t.Fatal(r)
		}
	}
	t.Log(f.git("worktree", "list"))
}

func (f *worktreeFixture) archive(id any, force bool) record {
	return rpc(f.T, f.c, record{"type": "archive_workspace_request", "workspaceId": id, "force": force}, "archive_workspace_response")
}
func TestWorktreeReuse(t *testing.T) {
	f := newWorktreeFixture(t)
	external := filepath.Join(t.TempDir(), "manual")
	f.git("worktree", "add", "-b", "manual", external)
	f.write(".git/worktrees/manual/paseo.json", "{}")
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "created"})
	reply := rpc(t, f.c, record{"type": "checkout.worktrees.list.request", "cwd": f.root}, "checkout.worktrees.list.response")
	rows := reply["worktrees"].([]any)
	if len(rows) != 3 || rows[0].(record)["containsCwd"] != true {
		t.Fatal(reply)
	}
	for _, path := range []string{external, w["workspaceDirectory"].(string)} {
		other := f.create(record{"kind": "directory", "projectId": w["projectId"], "path": path})
		if other["workspaceKind"] != "worktree" || other["projectId"] != w["projectId"] || other["gitRuntime"].(record)["isPaseoOwnedWorktree"] != (path != external) {
			t.Fatal(other)
		}
		if out := f.archive(other["id"], true); out["removedDirectory"] != false || out["error"] != nil {
			t.Fatal(out)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	t.Log(reply)
}

func TestWorktreeArchiveRecovery(t *testing.T) {
	f := newWorktreeFixture(t)
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "blue"})
	path := w["workspaceDirectory"].(string)
	other := f.create(record{"kind": "directory", "path": filepath.Join(path, "app")})
	t.Log("before", f.git("worktree", "list"))
	if out := f.archive(w["id"], true); out["removedDirectory"] != false {
		t.Fatal(out)
	}
	if err := os.WriteFile(filepath.Join(path, "extra"), []byte("pending"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := f.archive(other["id"], false); out["error"] == nil || out["warnings"].([]any)[0].(record)["code"] != "worktree.uncommitted_changes" {
		t.Fatal(out)
	}
	if err := os.Remove(filepath.Join(path, "extra")); err != nil {
		t.Fatal(err)
	}
	if out := f.archive(other["id"], false); out["removedDirectory"] != true {
		t.Fatal(out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Log("archived", f.git("worktree", "list"))
	f.addr = f.ok("restart")["listen"].(string)
	f.c = f.connect()
	inspect := rpc(t, f.c, record{"type": "workspace.recovery.inspect.request", "workspaceId": w["id"]}, "workspace.recovery.inspect.response")["state"].(record)
	if inspect["action"] != "restore" {
		t.Fatal(inspect)
	}
	if reply := rpc(t, f.c, record{"type": "workspace.recovery.restore.request", "workspaceId": w["id"]}, "workspace.recovery.restore.response"); reply["accepted"] != true {
		t.Fatal(reply)
	}
	if f.git("-C", path, "branch", "--show-current") != "blue" {
		t.Fatal("wrong branch")
	}
	t.Log("restored", f.git("worktree", "list"))
	for _, req := range []record{{"type": "archive_workspace_request", "workspaceId": w["id"], "requestId": "a"}, {"type": "workspace.archive.undo.request", "workspaceId": w["id"], "requestId": "b"}} {
		send(t, f.c, record{"type": "session", "message": req})
	}
	for _, id := range []string{"a", "b"} {
		msg := receive(t, f.c)["message"].(record)["payload"].(record)
		if msg["requestId"] != id || msg["error"] != nil || id == "b" && msg["accepted"] != true {
			t.Fatal(msg)
		}
		t.Log(msg)
	}
	if f.git("-C", path, "branch", "--show-current") != "blue" || len(f.ok("workspace", "ls")["entries"].([]any)) != 1 {
		t.Fatal("lost undo")
	}
}
func (f *worktreeFixture) allow(files ...string) {
	allowed, _ := json.Marshal(map[string][]string{f.root: files})
	f.ok("daemon", "config", "set", "worktrees.copyFiles", string(allowed))
}

func TestWorktreeInclude(t *testing.T) {
	f := newWorktreeFixture(t)
	f.write(".gitignore", "*.sample\ncache/\n")
	f.write(".worktreeinclude", "# examples\n*.sample\n!skip.sample\nnormal.txt\ncache/selected.sample\n")
	f.git("add", ".")
	f.git("commit", "-m", "rules")
	paths := []string{"local.sample", "skip.sample", "normal.txt", "cache/selected.sample", "cache/skip.sample"}
	for _, file := range paths {
		f.write(file, "example")
	}
	check := func(root string, allowed bool) {
		for _, file := range append(paths, "other.sample") {
			b, err := os.ReadFile(filepath.Join(root, file))
			if allowed && (file == "local.sample" || file == "cache/selected.sample") {
				if err != nil || string(b) != "example" {
					t.Fatal(file, string(b), err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatal("unexpected file", file)
			}
		}
	}
	req := record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "sample"}
	check(f.create(req)["workspaceDirectory"].(string), false)
	f.write("other.sample", "not authorized")
	f.allow(paths...)
	w := f.create(req)
	path := w["workspaceDirectory"].(string)
	check(path, true)
	f.write("local.sample", "changed")
	f.create(record{"kind": "directory", "path": path})
	check(path, true)
	t.Log("authorized copy", path)
}

func TestWorktreeCopyRollback(t *testing.T)       { testWorktreeCopyRollback(t, true) }
func TestWorktreeCopyParentConflict(t *testing.T) { testWorktreeCopyRollback(t, false) }
func testWorktreeCopyRollback(t *testing.T, linked bool) {
	f := worktreeWithProvider(t, true)
	f.write(".gitignore", "*.sample\n")
	f.write(".worktreeinclude", "*.sample\n")
	if !linked {
		f.write("config", "file")
	} else if err := os.Symlink("app", filepath.Join(f.root, "config")); err != nil {
		t.Skip("host does not permit symlinks")
	}
	f.git("add", ".")
	f.git("commit", "-m", "conflicting parent")
	if err := os.Remove(filepath.Join(f.root, "config")); err != nil {
		t.Fatal(err)
	}
	f.write("config/local.sample", "sample")
	f.allow("config/local.sample")
	before := f.git("worktree", "list")
	reply := rpc(t, f.c, record{"type": "workspace.create.request", "source": record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "unsafe"}}, "workspace.create.response")
	after := f.git("worktree", "list")
	t.Log(before, reply, after)
	if reply["errorCode"] != "worktree_copy_failed" || before != after || f.git("branch", "--list", "unsafe") != "" || len(f.ok("workspace", "ls")["entries"].([]any)) != 0 {
		t.Fatal(reply, after)
	}
	req := record{"type": "workspace.create.request", "idempotencyKey": "copy-failed", "source": record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "unsafe"}, "agent": record{"config": record{"provider": "codex"}, "initialPrompt": "test"}}
	marker := filepath.Join(filepath.Dir(f.home), ".codex", "started")
	for range 2 {
		r := rpc(t, f.c, req, "workspace.create.response")
		if r["errorCode"] != "worktree_copy_failed" || r["agent"] != nil || r["creation"].(record)["failedStage"] != "workspace" {
			t.Fatal(r)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) || before != f.git("worktree", "list") {
			t.Fatal("agent launched or worktree left behind", err)
		}
	}
	// Replace the conflicting destination with a regular directory and retry under a new key.
	f.git("add", "-u")
	f.git("commit", "-m", "remove conflict")
	req["idempotencyKey"] = "copy-success"
	r := rpc(t, f.c, req, "workspace.create.response")
	if r["error"] != nil || r["creation"].(record)["phase"] != "completed" {
		t.Fatal(r)
	}
	dir := r["workspace"].(record)["workspaceDirectory"]
	if r["agent"].(record)["cwd"] != dir {
		t.Fatal(r)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "sample" {
		t.Fatalf("copy not ready at launch: %q %v", b, err)
	}
	if again := rpc(t, f.c, req, "workspace.create.response"); again["agent"].(record)["id"] != r["agent"].(record)["id"] {
		t.Fatal(again)
	}

}

func TestWorktreeUnsafeRoot(t *testing.T) {
	f := newWorktreeFixture(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(f.home, "worktrees")); err != nil {
		t.Skip("host does not permit symlinks")
	}
	r := rpc(t, f.c, record{"type": "workspace.create.request", "source": record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "unsafe"}}, "workspace.create.response")
	entries, err := os.ReadDir(outside)
	if r["error"] == nil || len(entries) != 0 || err != nil {
		t.Fatal(r, entries, err)
	}
}
func TestWorktreeArchiveScope(t *testing.T) {
	f := newWorktreeFixture(t)
	w := rpc(t, f.c, record{"type": "create_paseo_worktree_request", "cwd": f.root, "worktreeSlug": "dual", "refName": "trunk"}, "create_paseo_worktree_response")["workspace"].(record)
	path := w["workspaceDirectory"].(string)
	second := f.create(record{"kind": "directory", "path": path})
	res := rpc(t, f.c, record{"type": "paseo_worktree_archive_request", "workspaceId": second["id"]}, "paseo_worktree_archive_response")
	if res["success"] != true || res["removedDirectory"] != false || f.ok("workspace", "ls")["entries"].([]any)[0].(record)["id"] != w["id"] {
		t.Fatal(res)
	}
	f.create(record{"kind": "directory", "path": path})
	res = rpc(t, f.c, record{"type": "paseo_worktree_archive_request", "worktreePath": path, "scope": "worktree"}, "paseo_worktree_archive_response")
	if res["success"] != true || res["removedDirectory"] != true || len(f.ok("workspace", "ls")["entries"].([]any)) != 0 {
		t.Fatal(res)
	}
}

func TestWorktreeCopyGrant(t *testing.T) {
	f := newWorktreeFixture(t)
	f.write(".gitignore", "*.sample\n")
	f.write(".worktreeinclude", "*.sample\n")
	f.write("byspace.json", `{"worktrees":{"copyFiles":{"*":["local.sample"]}}}`)
	f.write("local.sample", "ordinary sample")
	f.git("add", ".")
	f.git("commit", "-m", "rules")
	create := func() {
		w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "denied"})
		if _, err := os.Stat(filepath.Join(w["workspaceDirectory"].(string), "local.sample")); !os.IsNotExist(err) {
			t.Fatal(w, err)
		}
	}
	create()
	f.allow("local.sample")
	invitation := rpc(t, f.c, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Team", "targetPermissions": []string{"workspace.manage", "workspace.read", "workspace.write"}}, "access.invitation.create.response")
	f.c, _ = invited(t, f.addr, invitation["token"])
	if r := rpc(t, f.c, record{"type": "set_daemon_config_request", "config": record{"worktrees": record{"copyFiles": record{f.root: []string{"local.sample"}}}}}, "rpc_error"); r["code"] != "permission_denied" {
		t.Fatal(r)
	}
	create()
}

// The only copy of this commit is the detached HEAD of a temporary linked
// checkout. A normal Git object collection must not invalidate the archive.
func TestWorktreeDetachedRecoveryAfterGC(t *testing.T) {
	f := newWorktreeFixture(t)
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "detached"})
	dir := w["workspaceDirectory"].(string)
	f.git("-C", dir, "switch", "--detach")
	if err := os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("temporary"), 0600); err != nil {
		t.Fatal(err)
	}
	f.git("-C", dir, "add", "draft.txt")
	f.git("-C", dir, "commit", "-m", "unreferenced draft")
	head := f.git("-C", dir, "rev-parse", "HEAD")
	if r := f.archive(w["id"], false); r["removedDirectory"] != true {
		t.Fatal(r)
	}
	f.ok("stop")
	f.git("reflog", "expire", "--expire=now", "--all")
	f.git("gc", "--prune=now", "--quiet")
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	r := rpc(t, f.c, record{"type": "workspace.archive.undo.request", "workspaceId": w["id"]}, "workspace.archive.undo.response")
	if r["accepted"] != true || f.git("-C", dir, "rev-parse", "HEAD") != head || f.git("-C", dir, "branch", "--show-current") != "" || f.git("-C", dir, "show", "HEAD:draft.txt") != "temporary" {
		t.Fatal(r)
	}
	t.Log("restored detached commit", head)
}

// Pause at the Git process boundary, after the real command has completed
// but before its exit status reaches the Daemon. No repository hook runs.
func (f *worktreeFixture) gateGit() string {
	f.Helper()
	bin := f.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		f.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "git-path"), []byte(git), 0600); err != nil {
		f.Fatal(err)
	}
	name := "git"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if b, err := exec.Command("go", "build", "-o", filepath.Join(bin, name), "./testdata/git-gate").CombinedOutput(); err != nil {
		f.Fatalf("%s %v", b, err)
	}
	f.ok("stop")
	f.env = append(f.env, "PATH="+bin+string(os.PathListSeparator)+filepath.Dir(git))
	f.addr = f.ok("start")["listen"].(string)
	f.c = f.connect()
	return bin
}

func TestWorktreeTwoDeviceUndo(t *testing.T) {
	for _, event := range []string{"inspected", "removed"} {
		t.Run(event, func(t *testing.T) {
			f := newWorktreeFixture(t)
			gate := f.gateGit()
			w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "shared"})
			path := w["workspaceDirectory"].(string)
			var sibling any
			if event == "inspected" {
				sibling = f.create(record{"kind": "directory", "path": path})["id"]
				if err := os.WriteFile(filepath.Join(path, "pending.txt"), []byte("pending"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			second := f.connect()
			for _, c := range []*websocket.Conn{f.c, second} {
				c.SetReadDeadline(time.Now().Add(20 * time.Second))
			}
			if err := os.WriteFile(filepath.Join(gate, event), nil, 0600); err != nil {
				t.Fatal(err)
			}
			send(t, f.c, record{"type": "session", "message": record{"type": "archive_workspace_request", "workspaceId": w["id"], "requestId": "first", "force": true}})
			deadline := time.Now().Add(8 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(gate, "waiting")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("Git did not reach gate")
				}
				time.Sleep(10 * time.Millisecond)
			}
			_, err := os.Stat(path)
			if (event == "removed") != os.IsNotExist(err) {
				t.Fatal(event, err)
			}
			send(t, second, record{"type": "session", "message": record{"type": "workspace.archive.undo.request", "workspaceId": w["id"], "requestId": "second"}})
			if err = os.WriteFile(filepath.Join(gate, "released"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			archive := receive(t, f.c)["message"].(record)["payload"].(record)
			undo := receive(t, second)["message"].(record)["payload"].(record)
			if archive["requestId"] != "first" || archive["removedDirectory"] != (event == "removed") || archive["error"] != nil || undo["requestId"] != "second" || undo["accepted"] != true {
				t.Fatal(archive, undo)
			}
			current := map[any]bool{}
			for _, v := range f.ok("workspace", "ls")["entries"].([]any) {
				current[v.(record)["id"]] = true
			}
			if !current[w["id"]] || f.git("-C", path, "branch", "--show-current") != "shared" {
				t.Fatal(current)
			}
			if sibling != nil {
				if data, e := os.ReadFile(filepath.Join(path, "pending.txt")); e != nil || string(data) != "pending" || !current[sibling] {
					t.Fatal("lost sibling or uncommitted data", e, current)
				}
			}
			t.Log("undo sent at", event, archive, undo, "active", current)
		})
	}
}

func TestWorktreeWorkerInterruptedAfterRemoval(t *testing.T) {
	f := newWorktreeFixture(t)
	gate := f.gateGit()
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "interrupted"})
	dir := w["workspaceDirectory"].(string)
	before := f.ok("status")
	worker, err := os.FindProcess(int(before["workerPid"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Release()
	if err = os.WriteFile(filepath.Join(gate, "removed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	send(t, f.c, record{"type": "session", "message": record{"type": "archive_workspace_request", "workspaceId": w["id"], "requestId": "interrupt"}})
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, err = os.Stat(filepath.Join(gate, "waiting")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Git did not remove tree")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("directory still present", err)
	}
	if err = worker.Kill(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(gate, "released"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for {
		var status record
		b, e := f.cmd("status").Output()
		if e == nil && json.Unmarshal(b, &status) == nil && status["pid"] == before["pid"] && status["workerPid"] != nil && status["workerPid"] != before["workerPid"] && status["connectedDaemon"] == "reachable" {
			f.addr = status["listen"].(string)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("isolated worker did not restart")
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.c = f.connect()
	inspect := rpc(t, f.c, record{"type": "workspace.recovery.inspect.request", "workspaceId": w["id"]}, "workspace.recovery.inspect.response")["state"].(record)
	if inspect["action"] != "restore" {
		t.Fatal(inspect)
	}
	restored := rpc(t, f.c, record{"type": "workspace.recovery.restore.request", "workspaceId": w["id"]}, "workspace.recovery.restore.response")
	if restored["accepted"] != true || f.git("-C", dir, "branch", "--show-current") != "interrupted" {
		t.Fatal(restored)
	}
	t.Log("worker interrupted after disk removal", inspect, restored)
}
