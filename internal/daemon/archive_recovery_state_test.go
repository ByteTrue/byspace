package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestArchivedDirectoryRecoveryState(t *testing.T) {
	const id = "wks_0000000000000065"
	for _, tc := range []struct {
		name              string
		managed, existing bool
		wantBranch        any
	}{
		{"missing project workspace directory", false, false, nil},
		{"recreated managed directory has no branch", true, false, nil},
		{"existing managed directory retains branch", true, true, "old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			managed := tc.managed
			d := localDirectoryFixture(t)
			root := t.TempDir()
			d.a = &access{home: root}
			path := filepath.Join(root, "missing")
			var project, projectRoot any = "p", root
			if managed {
				project, projectRoot = nil, nil
				path = filepath.Join(root, "workspaces", id)
				if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.existing {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if !managed {
				if _, err := d.Exec("UPDATE projects SET root=?, descriptor=json_set(descriptor,'$.projectRootPath',?) WHERE id='p'", root, root); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(result{"id": id, "name": "Example", "workspaceKind": "directory", "workspaceDirectory": path, "projectId": project, "projectRootPath": projectRoot, "branch": "old"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = d.Exec("INSERT INTO workspaces VALUES(?,?,?,'2026-01-01',1,?)", id, path, project, string(raw)); err != nil {
				t.Fatal(err)
			}
			out, err := d.run(directoryRequest{Type: "workspace.recovery.inspect.request", WorkspaceID: id})
			if err != nil {
				t.Fatal(err)
			}
			state := out["state"].(result)
			if !tc.existing {
				if _, err = os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("inspection created directory", err)
				}
			}
			if managed {
				want := "recreate_directory"
				if tc.existing {
					want = "unarchive"
				}
				if state["action"] != want || state["branch"] != tc.wantBranch {
					t.Errorf("inspection: %v", state)
				}
			} else if state["reason"] != "workspace_directory_missing" {
				t.Errorf("inspection: %v", state)
			}
			out, err = d.run(directoryRequest{Type: "workspace.recovery.restore.request", WorkspaceID: id})
			if err != nil || out["accepted"] != managed {
				t.Fatal(out, err)
			}
			if managed {
				w, e := d.loadWorkspace(id)
				if e != nil || w["branch"] != tc.wantBranch || !isDir(path) {
					t.Errorf("restored: %v %v", w, e)
				}
			} else if out["error"] != "The archived workspace directory no longer exists and cannot be recreated." || len(d.changes) != 0 || isDir(path) {
				t.Errorf("rejected: %v", out)
			}
		})
	}
}
