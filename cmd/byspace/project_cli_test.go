package main_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectCommands(t *testing.T) {
	f, addr := startPrivate(t)
	base := t.TempDir()
	root := filepath.Join(base, "Demo app")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(root, "keep.txt")
	if err := os.WriteFile(note, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := f.cmd("project", "create", "Demo app")
	cmd.Dir = base
	b, err := cmd.CombinedOutput()
	var project record
	if err != nil || json.Unmarshal(b, &project) != nil || len(project) != 4 || project["path"] != root || project["kind"] != "non_git" || project["name"] != "Demo app" {
		t.Fatalf("%s %v", b, err)
	}
	id := project["projectId"].(string)
	run := func(args ...string) string {
		t.Helper()
		c := exec.Command(binary, append([]string{"--home=" + f.home, "project"}, args...)...)
		c.Dir = root
		c.Env = f.env
		b, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s %v", args, b, err)
		}
		return string(b)
	}
	if got := run("create", "-q"); got != id+"\n" {
		t.Fatal(got)
	}
	if got := run("create", "--format=yaml"); !strings.HasPrefix(got, "projectId: ") || !strings.Contains(got, "\npath: ") {
		t.Fatal(got)
	}
	if got := run("create", "--no-color"); !strings.HasPrefix(got, "PROJECT ID") || !strings.Contains(got, id) {
		t.Fatal(got)
	}
	if got := f.ok("project", "rename", id, "  New name  "); got["name"] != "New name" || got["projectId"] != id || len(got) != 2 {
		t.Fatal(got)
	}
	if got := run("ls", "--json"); !strings.Contains(got, "New name") {
		t.Fatal(got)
	}
	if got := f.ok("project", "rename", id, "--reset"); got["name"] != nil || len(got) != 2 {
		t.Fatal(got)
	}
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	removed := f.ok("project", "delete", id)
	ids := removed["removedWorkspaceIds"].([]any)
	if len(ids) != 1 || ids[0] != w["id"] || removed["projectId"] != id || len(removed) != 2 {
		t.Fatal(removed)
	}
	if got := run("ls", "--json"); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	if b, e := os.ReadFile(note); e != nil || string(b) != "local" {
		t.Fatal(e)
	}
}

func TestProjectCommandErrors(t *testing.T) {
	f, _ := startPrivate(t)
	for _, tc := range []struct {
		code string
		args []string
	}{
		{"PROJECT_CREATE_FAILED", []string{"create", filepath.Join(t.TempDir(), "absent")}},
		{"PROJECT_RENAME_FAILED", []string{"rename", "missing", "New"}},
		{"PROJECT_DELETE_FAILED", []string{"delete", "missing", "--force"}},
		{"INVALID_OPTIONS", []string{"rename", "id", "New", "--reset"}},
		{"INVALID_OPTIONS", []string{"create", "--force"}},
		{"INVALID_OPTIONS", []string{"delete", "id", "--raw-json"}},
		{"MISSING_NAME", []string{"rename", "id", " "}},
	} {
		cmd := f.cmd(append([]string{"project"}, tc.args...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		b, err := cmd.Output()
		var msg struct {
			Error struct{ Code, Message string }
		}
		if err == nil || cmd.ProcessState.ExitCode() != 1 || len(b) != 0 || json.Unmarshal(stderr.Bytes(), &msg) != nil || msg.Error.Code != tc.code || msg.Error.Message == "" {
			t.Fatalf("%v: %s %s %v", tc.args, b, stderr.String(), err)
		}
	}
}

func TestProjectDeleteBlocked(t *testing.T) {
	f := newWorktreeFixture(t)
	w := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "pending"})
	note := filepath.Join(w["workspaceDirectory"].(string), "pending.txt")
	if err := os.WriteFile(note, []byte("not committed"), 0600); err != nil {
		t.Fatal(err)
	}
	id := w["projectId"].(string)
	cmd := f.cmd("project", "delete", id)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	var msg struct {
		Error struct {
			Code, Message string
			Details       struct {
				ProjectID string
				Blocked   []record
			}
		}
	}
	if err == nil || len(b) != 0 || json.Unmarshal(stderr.Bytes(), &msg) != nil || msg.Error.Code != "PROJECT_REMOVE_BLOCKED" || msg.Error.Details.ProjectID != id || len(msg.Error.Details.Blocked) != 1 || msg.Error.Details.Blocked[0]["workspaceId"] != w["id"] || !strings.Contains(msg.Error.Message, w["id"].(string)) {
		t.Fatalf("%s %s %v", b, stderr.String(), err)
	}
	if b, err := os.ReadFile(note); err != nil || string(b) != "not committed" {
		t.Fatal(err)
	}
}
