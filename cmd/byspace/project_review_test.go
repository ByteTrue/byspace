package main_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestProjectRenameProjection(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	other, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	rename := func(id, name any) record {
		return rpc(t, c, record{"type": "project.rename.request", "projectId": id, "customName": name}, "project.rename.response")
	}
	if r := rename("absent", "test"); r["accepted"] != false || r["error"] != "Project not found" {
		t.Fatal(r)
	}
	for _, name := range []string{"", "  Named  ", "  ", "Saved"} {
		r := rename(w["projectId"], name)
		var expected any
		display := filepath.Base(root)
		if name == "  Named  " {
			expected, display = "Named", "Named"
		} else if name == "Saved" {
			expected, display = "Saved", "Saved"
		}
		if r["accepted"] != true || r["customName"] != expected || r["error"] != nil {
			t.Fatal(r)
		}
		proj := rpc(t, other, record{"type": "project.list.request"}, "project.list.response")["projects"].([]any)[0].(record)
		entry := rpc(t, other, record{"type": "fetch_workspaces_request"}, "fetch_workspaces_response")["entries"].([]any)[0].(record)
		for _, v := range []record{proj, entry} {
			if v["projectDisplayName"] != display || v["projectCustomName"] != expected {
				t.Fatal(v)
			}
		}
	}
	f.ok("restart")
	if f.ok("project", "ls")["projects"].([]any)[0].(record)["projectDisplayName"] != "Saved" {
		t.Fatal("name lost on restart")
	}
}

func TestProjectSettingsSave(t *testing.T) {
	f := newWorktreeFixture(t)
	f.write("paseo.json", "original")
	w := f.create(record{"kind": "directory", "path": f.root})
	read := func() record {
		return rpc(t, f.c, record{"type": "read_project_config_request", "repoRoot": f.root}, "read_project_config_response")
	}
	save := func(root string, revision, config any) record {
		return rpc(t, f.c, record{"type": "write_project_config_request", "repoRoot": root, "config": config, "expectedRevision": revision}, "write_project_config_response")
	}
	config := record{"metadataGeneration": record{"branchName": record{"instructions": "Orchid"}}, "scripts": record{"test": record{"command": "echo test"}}}
	if v := save(t.TempDir(), nil, config); v["ok"] != false || v["error"].(record)["code"] != "project_not_found" {
		t.Fatal(v)
	}
	saved := save(f.root, nil, config)
	if saved["ok"] != true || saved["revision"] == nil || !reflect.DeepEqual(read()["config"], config) {
		t.Fatal(saved)
	}
	f.approve("test")
	config["scripts"] = record{"test": record{"command": "echo changed"}}
	newer := save(f.root, saved["revision"], config)
	if newer["ok"] != true {
		t.Fatal(newer)
	}
	if v := save(f.root, saved["revision"], record{}); v["ok"] != false || v["error"].(record)["code"] != "stale_project_config" || !reflect.DeepEqual(v["error"].(record)["currentRevision"], newer["revision"]) {
		t.Fatal(v)
	}
	if v := save(f.root, newer["revision"], record{"scripts": "bad"}); v["ok"] != false || v["error"].(record)["code"] != "invalid_project_config" {
		t.Fatal(v)
	}
	if !reflect.DeepEqual(read()["config"], config) {
		t.Fatal("invalid or stale update changed file")
	}
	if b, err := os.ReadFile(filepath.Join(f.root, "paseo.json")); err != nil || string(b) != "original" {
		t.Fatal("original file changed")
	}
	if v := rpc(t, f.c, record{"type": "workspace.script.start.request", "workspaceId": w["id"], "scriptName": "test"}, "workspace.script.start.response"); v["error"] == nil {
		t.Fatal("changed script inherited permission")
	}
}

func TestProjectRemoveAndRestore(t *testing.T) {
	f, addr := startPrivate(t)
	c, server := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if server["features"].(record)["projectRemove"] != true {
		t.Fatal("project removal unavailable in Expo")
	}
	root := t.TempDir()
	note := filepath.Join(root, "keep")
	if err := os.WriteFile(note, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	sync := rpc(t, c, record{"type": "project.list.request", "sync": record{}}, "project.list.response")["sync"].(record)
	invite := rpc(t, c, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader", "targetPermissions": []string{"workspace.read"}}, "access.invitation.create.response")
	reader, _ := invited(t, addr, invite["token"])
	if denied := rpc(t, reader, record{"type": "project.remove.request", "projectId": w["projectId"], "force": true}, "rpc_error"); denied["code"] != "permission_denied" {
		t.Fatal(denied)
	}
	r := rpc(t, c, record{"type": "project.remove.request", "projectId": w["projectId"]}, "project.remove.response")
	if r["accepted"] != true || !reflect.DeepEqual(r["removedWorkspaceIds"], []any{w["id"]}) {
		t.Fatal(r)
	}
	if b, e := os.ReadFile(note); e != nil || string(b) != "mine" {
		t.Fatal("project file changed")
	}
	delta := rpc(t, c, record{"type": "project.list.request", "sync": record{"generation": sync["generation"], "afterSeq": sync["headSeq"]}}, "project.list.response")
	if len(delta["projects"].([]any)) != 0 || len(delta["sync"].(record)["removals"].([]any)) != 1 {
		t.Fatal(delta)
	}
	if len(f.ok("workspace", "ls")["entries"].([]any)) != 0 {
		t.Fatal("still active")
	}
	if got := rpc(t, c, record{"type": "workspace.archive.undo.request", "workspaceId": w["id"]}, "workspace.archive.undo.response"); got["accepted"] != true {
		t.Fatal(got)
	}
	if f.ok("workspace", "ls")["entries"].([]any)[0].(record)["projectId"] != f.ok("project", "ls")["projects"].([]any)[0].(record)["projectId"] {
		t.Fatal("restored workspace not linked")
	}
}
