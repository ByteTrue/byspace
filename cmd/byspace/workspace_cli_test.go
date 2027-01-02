package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgentImplicitWorkspaceVisibility(t *testing.T) {
	f, addr := codexFixture(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	dir := t.TempDir()
	makeAgent := func(background bool) string {
		t.Helper()
		res := rpc(t, c, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": dir}, "background": background, "initialPrompt": "complete"}, "agent.create.response")
		if res["agent"] == nil {
			t.Fatal(res)
		}
		a := res["agent"].(record)
		waitAgentTool(t, c, a["id"].(string), "idle")
		return a["workspaceId"].(string)
	}
	hidden := makeAgent(true)
	visible := makeAgent(false)
	if hidden == visible {
		t.Fatal("new foreground agent reused hidden workspace")
	}
	for _, background := range []bool{false, true} {
		for _, resource := range []string{"workspaces", "agents"} {
			page := rpc(t, c, record{"type": "fetch_" + resource + "_request", "filter": record{"includeBackground": background}}, "fetch_"+resource+"_response")
			rows := page["entries"].([]any)
			if len(rows) != map[bool]int{true: 2, false: 1}[background] {
				t.Fatal(resource, background, len(rows))
			}
		}
	}
	for _, resource := range []string{"workspaces", "agents"} {
		page := rpc(t, c, record{"type": "fetch_" + resource + "_request", "includeBackground": true, "sync": record{}}, "fetch_"+resource+"_response")
		if len(page["entries"].([]any)) != 2 || page["sync"] == nil {
			t.Fatal("missing background in sync", resource)
		}
	}
	if info["features"].(record)["backgroundWorkspaces"] != true {
		t.Fatal("SDK cannot request background workspaces")
	}
}

func TestWorkspaceBackgroundVisibility(t *testing.T) {
	f := newWorktreeFixture(t)
	created := rpc(t, f.c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "background": true}, "workspace.create.response")["workspace"].(record)
	if created["background"] != true {
		t.Fatal(created)
	}
	if entries := f.ok("workspace", "ls")["entries"].([]any); len(entries) != 0 {
		t.Fatal(entries)
	}
}

func TestWorkspaceCLI(t *testing.T) {
	f, _ := startPrivate(t)
	w := f.ok("workspace", "create", "--title", "Hidden", "--background")
	if w["isolation"] != "managed" || w["background"] != true || w["name"] != "Hidden" || w["project"] != "No project" || len(w) != 7 {
		t.Fatal(w)
	}
	id := w["workspaceId"].(string)
	if info, err := os.Stat(w["cwd"].(string)); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
	if entries := f.ok("workspace", "ls")["entries"].([]any); len(entries) != 0 {
		t.Fatal(entries)
	}
	got, err := f.cmd("workspace", "ls", "--background").CombinedOutput()
	var rows []record
	if err != nil || json.Unmarshal(got, &rows) != nil || len(rows) != 1 || rows[0]["workspaceId"] != id || rows[0]["background"] != true {
		t.Fatalf("%s %v", got, err)
	}
	table := exec.Command(binary, "--home", f.home, "workspace", "ls", "--background")
	table.Env = f.env
	if b, err := table.CombinedOutput(); err != nil || !strings.Contains(string(b), "BACKGROUND") || !strings.HasSuffix(strings.TrimSpace(string(b)), "yes") {
		t.Fatalf("%s %v", b, err)
	}
	if v := f.ok("workspace", "rename", id, "  Client A  "); v["title"] != "Client A" || v["workspaceId"] != id || len(v) != 2 {
		t.Fatal(v)
	}
	if v := f.ok("workspace", "rename", id, "--reset"); v["title"] != nil || len(v) != 2 {
		t.Fatal(v)
	}
	base := t.TempDir()
	p := f.ok("project", "create", base)
	cmd := f.cmd("workspace", "create", "--isolation=local", "--project", p["projectId"].(string), "--path", ".", "--no-background")
	cmd.Dir = base
	got, err = cmd.CombinedOutput()
	var local record
	if err != nil || json.Unmarshal(got, &local) != nil || local["cwd"] != base || local["isolation"] != "local" || local["background"] != false || local["project"] != p["name"] {
		t.Fatalf("%s %v", got, err)
	}
}

func TestWorkspaceCLIWorktree(t *testing.T) {
	f := newWorktreeFixture(t)
	p := f.ok("project", "create", f.root)
	w := f.ok("workspace", "create", "--project", p["projectId"].(string), "--isolation", "worktree", "--new-branch", "feature/test", "--base", "refs/heads/trunk", "--worktree-slug", "feature")
	if w["isolation"] != "worktree" || w["name"] != "feature/test" || filepath.Base(w["cwd"].(string)) != "feature" {
		t.Fatal(w)
	}
	f.git("branch", "existing")
	other := f.ok("workspace", "create", "--path", f.root, "--isolation", "worktree", "--mode", "checkout-branch", "--branch", "existing", "--worktree-slug", "checkout")
	if other["name"] != "existing" || other["cwd"] == w["cwd"] {
		t.Fatal(other)
	}
}

func TestWorkspaceCLIInvalid(t *testing.T) {
	f, _ := startPrivate(t)
	for _, args := range [][]string{{"--path", "."}, {"--isolation", "managed", "--project", "id"}, {"--isolation", "local", "--branch", "other"}, {"--isolation", "worktree", "--mode", "checkout-branch"}, {"--isolation", "worktree", "--mode", "checkout-pr", "--pr-number", "0"}, {"--isolation", "worktree", "--mode", "branch-off", "--branch", "foo"}} {
		b, err := f.cmd(append([]string{"workspace", "create"}, args...)...).CombinedOutput()
		if err == nil || !strings.Contains(string(b), "WORKSPACE_CREATE_FAILED") {
			t.Fatalf("%v: %s %v", args, b, err)
		}
	}
	if entries := f.ok("workspace", "ls")["entries"].([]any); len(entries) != 0 {
		t.Fatal(entries)
	}
}

func TestWorkspaceCLISetup(t *testing.T) {
	f := newWorktreeFixture(t)
	f.write("byspace.json", `{"worktree":{"setup":["echo first","echo second>prepared.txt"]}}`)
	f.git("add", "byspace.json")
	f.git("commit", "-m", "fixture")
	create := func(slug string) record {
		return f.ok("workspace", "create", "--isolation", "worktree", "--path", f.root, "--worktree-slug", slug)
	}
	check := func(w record) {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); ; {
			state := f.ok("script", "status", "@setup", "--workspace", w["workspaceId"].(string))["snapshot"].(record)
			if state["status"] == "completed" {
				break
			}
			if state["status"] != "running" || time.Now().After(deadline) {
				t.Fatal(state)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if b, e := os.ReadFile(filepath.Join(w["cwd"].(string), "prepared.txt")); e != nil || strings.TrimSpace(string(b)) != "second" {
			t.Fatalf("%s %v", b, e)
		}
	}
	manual := create("manual")
	f.approve("@setup")
	check(create("automatic"))
	id := manual["workspaceId"].(string)
	if r := f.ok("workspace", "setup", id); r["workspaceId"] != id || r["status"] != "started" {
		t.Fatal(r)
	}
	check(manual)
	if r := f.ok("workspace", "setup", id); r["status"] != "already_allowed" {
		t.Fatal(r)
	}
}

func TestWorkspaceArchiveCLI(t *testing.T) {
	f, _ := startPrivate(t)
	w := f.ok("workspace", "create")
	id := w["workspaceId"].(string)
	path := filepath.Join(w["cwd"].(string), "keep.txt")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := f.cmd("workspace", "archive", id).CombinedOutput()
	var failure struct {
		Error struct {
			Code, Message string
			Details       struct {
				WorkspaceID string
				Warnings    []record
			}
		}
	}
	if err == nil || json.Unmarshal(data, &failure) != nil || failure.Error.Code != "WORKSPACE_ARCHIVE_BLOCKED" || !strings.Contains(failure.Error.Message, "--force") {
		t.Fatalf("%s %v", data, err)
	}
	details := failure.Error.Details
	if details.WorkspaceID != id || len(details.Warnings) != 1 || details.Warnings[0]["code"] != "directory.not_empty" {
		t.Fatal(details)
	}
	if entries := f.ok("workspace", "ls")["entries"].([]any); len(entries) != 1 {
		t.Fatal(entries)
	}
	out := f.ok("workspace", "archive", id, "--force")
	retained, _ := out["directoryLeftBehind"].(record)
	if out["workspaceId"] != id || out["status"] != "archived" || out["archivedAt"] == nil || out["removedDirectory"] != false || len(out) != 5 {
		t.Fatal(out)
	}
	if retained["path"] != w["cwd"] || retained["reason"] == nil {
		t.Fatal(out)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
		t.Fatal(string(b), err)
	}
	if entries := f.ok("workspace", "ls")["entries"].([]any); len(entries) != 0 {
		t.Fatal(entries)
	}
	empty := f.ok("workspace", "create")
	if v := f.ok("workspace", "archive", empty["workspaceId"].(string)); v["removedDirectory"] != true || len(v) != 4 {
		t.Fatal(v)
	}
	if data, err = f.cmd("workspace", "archive", "missing").CombinedOutput(); err == nil || !strings.Contains(string(data), "WORKSPACE_ARCHIVE_FAILED") {
		t.Fatalf("%s %v", data, err)
	}
	base := t.TempDir()
	local := f.ok("workspace", "create", "--isolation", "local", "--path", base)
	localID := local["workspaceId"].(string)
	quiet := exec.Command(binary, "--home", f.home, "workspace", "archive", localID, "-q")
	quiet.Env = f.env
	if data, err = quiet.CombinedOutput(); err != nil || strings.TrimSpace(string(data)) != localID {
		t.Fatalf("%s %v", data, err)
	}
	if _, err := os.Stat(base); err != nil {
		t.Fatal(err)
	}
}
