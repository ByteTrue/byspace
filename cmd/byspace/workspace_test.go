package main_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/local"
	"github.com/gorilla/websocket"
	_ "github.com/ncruces/go-sqlite3/driver"
)

func TestWorkspaceStoreMigration(t *testing.T) {
	f := isolated(t)
	if err := local.MkdirPrivate(f.home); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(f.home, "access.json")
	prior := []byte(`{"Version":1,"Accounts":[{"id":"owner","label":"Owner","permissions":["access.manage"]},{"id":"acct_test","label":"Only read","permissions":["workspace.read"]}],"Invitations":[{"id":"inv_test","targetKind":"existing_account","targetAccountId":"acct_test","expiresAt":"2099-01-01T00:00:00Z","spent":false}]}`)
	if err := os.WriteFile(name, prior, 0600); err != nil {
		t.Fatal(err)
	}
	if len(f.ok("access", "ls")["invitations"].([]any)) != 1 {
		t.Fatal("invitation lost")
	}
	f.ok("access", "revoke", "inv_test")
	if err := os.WriteFile(name, prior, 0600); err != nil {
		t.Fatal(err)
	}
	next := f.ok("access", "ls")
	if len(next["invitations"].([]any)) != 0 || next["accounts"].([]any)[1].(record)["label"] != "Only read" {
		t.Fatal("stale snapshot replayed")
	}
	db := filepath.Join(f.home, "byspace.db")
	if err := os.WriteFile(db, []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := f.cmd("access", "ls").CombinedOutput(); err == nil || !strings.Contains(string(out), "DATABASE_OPEN") {
		t.Fatalf("corruption ignored: %s", out)
	}
	if b, _ := os.ReadFile(db); string(b) != "damaged" {
		t.Fatal("original overwritten")
	}
}

func TestWorkspaceProjectRoot(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := filepath.Join(t.TempDir(), "Selected")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	hints := rpc(t, c, record{"type": "directory_suggestions_request", "query": root[:len(root)-2]}, "directory_suggestions_response")
	if len(hints["directories"].([]any)) != 1 || hints["directories"].([]any)[0] != root {
		t.Fatal(hints)
	}
	req := record{"type": "project.add.request", "cwd": root}
	p := rpc(t, c, req, "project.add.response")["project"].(record)
	if p["projectRootPath"] != root || !strings.HasPrefix(p["projectId"].(string), "prj_") || !strings.HasPrefix(p["projectKey"].(string), "host:") {
		t.Fatal(p)
	}
	if rpc(t, c, req, "project.add.response")["project"].(record)["projectId"] != p["projectId"] {
		t.Fatal("root duplicated")
	}
	f.ok("restart")
	list := f.ok("project", "ls")["projects"].([]any)
	if len(list) != 1 || list[0].(record)["projectId"] != p["projectId"] {
		t.Fatal(list)
	}
}

func TestWorkspaceSharedDirectory(t *testing.T) {
	f, addr := startPrivate(t)
	open := func() *websocket.Conn {
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		return c
	}
	writer, reader := open(), open()
	root := t.TempDir()
	initial := rpc(t, reader, record{"type": "fetch_workspaces_request", "subscribe": record{}, "sync": record{}}, "fetch_workspaces_response")
	sync := initial["sync"].(record)
	for _, name := range []string{"One", "Two"} {
		w := rpc(t, writer, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}, "title": name}, "workspace.create.response")["workspace"].(record)
		update := receive(t, reader)["message"].(record)["payload"].(record)
		if update["workspace"].(record)["id"] != w["id"] || w["name"] != name || update["subscriptionId"] != initial["subscriptionId"] {
			t.Fatal(update)
		}
	}
	reader.Close()
	changed := rpc(t, writer, record{"type": "fetch_workspaces_request", "sync": record{"generation": sync["generation"], "afterSeq": sync["headSeq"]}}, "fetch_workspaces_response")
	if changed["sync"].(record)["mode"] != "changes" || len(changed["entries"].([]any)) != 2 {
		t.Fatal(changed)
	}
	f.ok("restart")
	list := f.ok("workspace", "ls")["entries"].([]any)
	if len(list) != 2 || list[0].(record)["id"] == list[1].(record)["id"] {
		t.Fatal(list)
	}
}

func TestWorkspaceArchiveRestore(t *testing.T) {
	for _, kind := range []string{"managed_directory", "directory"} {
		f, addr := startPrivate(t)
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		root := t.TempDir()
		w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": kind, "path": root}}, "workspace.create.response")["workspace"].(record)
		path := w["workspaceDirectory"].(string)
		id := w["id"]
		reply := rpc(t, c, record{"type": "archive_workspace_request", "workspaceId": id}, "archive_workspace_response")
		if reply["error"] != nil || reply["removedDirectory"] != (kind == "managed_directory") {
			t.Fatal(reply)
		}
		if _, err := os.Stat(path); os.IsNotExist(err) != (kind == "managed_directory") {
			t.Fatal(path, err)
		}
		if len(f.ok("workspace", "ls")["entries"].([]any)) != 0 {
			t.Fatal("archive still active")
		}
		archived := rpc(t, c, record{"type": "workspace.archive.list.request", "limit": 20}, "workspace.archive.list.response")["workspaces"].([]any)
		if len(archived) != 1 || archived[0].(record)["workspaceId"] != id {
			t.Fatal(archived)
		}
		action := "workspace.archive.undo"
		if kind == "managed_directory" {
			action = "workspace.recovery.restore"
		}
		if rpc(t, c, record{"type": action + ".request", "workspaceId": id}, action+".response")["accepted"] != true {
			t.Fatal("restore rejected")
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			t.Fatal(path, err)
		}
		if f.ok("workspace", "ls")["entries"].([]any)[0].(record)["id"] != id {
			t.Fatal("restored wrong workspace")
		}
		c.Close()
		f.ok("stop")
		addr = f.ok("start")["listen"].(string)
		c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		if rpc(t, c, record{"type": "fetch_workspace_request", "workspaceId": id}, "fetch_workspace_response")["workspace"] == nil {
			t.Fatal("restore lost on restart")
		}
	}
}

func TestWorkspaceConcurrentLabels(t *testing.T) {
	f, addr := startPrivate(t)
	clients := []*websocket.Conn{}
	for range 2 {
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		clients = append(clients, c)
	}
	c := clients[0]
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	for _, name := range []string{"Active", "Review"} {
		rpc(t, c, record{"type": "workspace.label.assignment.set.request", "workspaceId": w["id"], "assigned": true, "label": record{"name": name, "color": "sky"}}, "workspace.label.assignment.set.response")
	}
	if got := rpc(t, c, record{"type": "workspace.label.update.request", "name": "Review", "newName": "active", "color": "pink"}, "rpc_error"); got["code"] != "label_name_taken" {
		t.Fatal(got)
	}
	for j, c := range clients {
		send(t, c, record{"type": "session", "message": record{"type": "workspace.label.update.request", "requestId": "change", "name": "Active", "newName": []string{"Done", "Merged"}[j]}})
	}
	successes := 0
	for _, c := range clients {
		msg := receive(t, c)["message"].(record)
		if msg["type"] == "workspace.label.update.response" {
			successes++
		} else if msg["payload"].(record)["code"] != "label_not_found" {
			t.Fatal(msg)
		}
	}
	if successes != 1 {
		t.Fatal("expected exactly one rename")
	}
	f.ok("restart")
	labels := f.ok("workspace", "ls")["entries"].([]any)[0].(record)["labels"].([]any)
	if len(labels) != 2 || labels[0] == "Active" || labels[1] != "Review" {
		t.Fatal(labels)
	}
}

func TestWorkspaceCloneTrustedProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("isolated sh transport fixture")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("requires git")
	}
	f := isolated(t)
	root := filepath.Dir(f.home)
	src := filepath.Join(root, "source")
	initialize := exec.Command(git, "init", "-q", src)
	initialize.Env = f.env
	if err = initialize.Run(); err != nil {
		t.Fatal(err)
	}
	// A process boundary adapter accepts only the expected GitHub target and
	// substitutes our isolated local repository. No remote or credentials.
	script := fmt.Sprintf(`#!/bin/sh
last=""
for arg in "$@"; do prev="$last"; last="$arg"; done
test "$prev" = https://github.com/example/Foo.git || exit 10
export GIT_ALLOW_PROTOCOL=file
exec %q clone --quiet -- %q "$last"
`, git, src)
	if err = os.WriteFile(filepath.Join(root, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	target := filepath.Join(root, "projects")
	req := record{"type": "project.github.clone.request", "repo": "example/Foo", "cloneProtocol": "https", "targetDirectory": target}
	result := rpc(t, c, req, "project.github.clone.response")
	path := filepath.Join(target, "Foo")
	if result["error"] != nil || result["checkoutPath"] != path || result["project"].(record)["projectKind"] != "git" {
		t.Fatal(result)
	}
	if _, err = os.Stat(filepath.Join(path, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if rpc(t, c, req, "project.github.clone.response")["error"] == nil {
		t.Fatal("existing checkout overwritten")
	}
	req["repo"] = "example/.."
	if rpc(t, c, req, "project.github.clone.response")["error"] == nil {
		t.Fatal("unsafe repository accepted")
	}
}

func TestWorkspaceRefusesNewerStorage(t *testing.T) {
	f := isolated(t)
	f.ok("access", "ls")
	path := filepath.Join(f.home, "byspace.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	// Generate a future host's on-disk fixture, not a query of live storage.
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS schema_versions(min_reader_version INTEGER); DELETE FROM schema_versions; INSERT INTO schema_versions(min_reader_version) VALUES(9999)")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := f.cmd("access", "ls").CombinedOutput(); err == nil || !strings.Contains(string(out), "DATABASE_SCHEMA_TOO_NEW") {
		t.Fatalf("downgrade accepted: %s", out)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("overwrote newer data")
	}
}

func TestWorkspaceFilteredObservation(t *testing.T) {
	f, addr := startPrivate(t)
	reader, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	writer, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, reader, record{"type": "fetch_workspaces_request", "filter": record{"query": "Design"}, "subscribe": record{}}, "fetch_workspaces_response")
	var id any
	for _, title := range []string{"Review", "Design"} {
		w := rpc(t, writer, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "title": title}, "workspace.create.response")
		id = w["workspace"].(record)["id"]
	}
	up := receive(t, reader)["message"].(record)["payload"].(record)
	if up["workspace"].(record)["id"] != id {
		t.Fatal("unrelated workspace notified")
	}
	rpc(t, writer, record{"type": "workspace.title.set.request", "workspaceId": id, "title": "Reviewed"}, "workspace.title.set.response")
	down := receive(t, reader)["message"].(record)["payload"].(record)
	if down["kind"] != "remove" || down["id"] != id {
		t.Fatal(down)
	}
	rpc(t, reader, record{"type": "subscription.release.request", "subscriptionId": sub["subscriptionId"]}, "subscription.release.response")
	rpc(t, writer, record{"type": "workspace.title.set.request", "workspaceId": id, "title": "Design"}, "workspace.title.set.response")
	if rpc(t, reader, record{"type": "fetch_workspace_request", "workspaceId": id}, "fetch_workspace_response")["workspace"].(record)["title"] != "Design" {
		t.Fatal("release lost data")
	}
}

func TestWorkspaceEquivalenceAndProjectChanges(t *testing.T) {
	f, addr := startPrivate(t)
	c, status := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if status["features"].(record)["directorySync"] != true {
		t.Fatal("missing directorySync")
	}
	baseline := rpc(t, c, record{"type": "project.list.request", "sync": record{}}, "project.list.response")["sync"].(record)
	root := t.TempDir()
	for _, dir := range []string{"app", ".git"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[remote \"origin\"]\n url = git@github.com:Example/Repo.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "app")
	p := rpc(t, c, record{"type": "project.add.request", "cwd": path}, "project.add.response")["project"].(record)
	if p["projectKey"] != "remote:github.com/example/repo#subdir:app" || p["projectRootPath"] != path {
		t.Fatal(p)
	}
	req := record{"type": "project.list.request", "sync": record{"generation": baseline["generation"], "afterSeq": baseline["headSeq"]}}
	delta := rpc(t, c, req, "project.list.response")
	if delta["sync"].(record)["mode"] != "changes" || len(delta["projects"].([]any)) != 1 {
		t.Fatal(delta)
	}
	req["sync"].(record)["afterSeq"] = delta["sync"].(record)["headSeq"]
	if len(rpc(t, c, req, "project.list.response")["projects"].([]any)) != 0 {
		t.Fatal("unchanged project replayed")
	}
	if code := rpc(t, c, record{"type": "fetch_workspaces_request", "sync": record{}, "filter": record{"query": "x"}}, "rpc_error")["code"]; code != "invalid_request" {
		t.Fatal(code)
	}
}
