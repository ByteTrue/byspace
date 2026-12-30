package main_test

import (
	"path/filepath"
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
