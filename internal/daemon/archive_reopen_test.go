package daemon

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryRecoveryAfterReopen(t *testing.T) {
	const id = "wks_0000000000000067"
	const archived = "2026-01-01T00:00:00Z"
	for _, tc := range []struct {
		name              string
		managed, existing bool
		action            string
		preview           any
	}{
		{"ordinary empty", false, true, "unarchive", nil},
		{"ordinary missing", false, false, "", nil},
		{"managed empty", true, true, "unarchive", "old"},
		{"managed missing", true, false, "recreate_directory", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			file := filepath.Join(home, "archive.db")
			path := filepath.Join(home, "ordinary")
			var project, root, branch any = "p", path, nil
			if tc.managed {
				path = filepath.Join(home, "workspaces", id)
				if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				project, root, branch = nil, nil, "old"
			}
			if tc.existing {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := json.Marshal(result{"id": id, "name": "Sample", "workspaceKind": "directory", "projectId": project, "projectRootPath": root, "workspaceDirectory": path, "branch": branch})
			if err != nil {
				t.Fatal(err)
			}

			// Every phase commits, then closes the only connection before the next open.
			phase := func(fn func(*directoryTx)) {
				t.Helper()
				db, e := sql.Open("sqlite3", file)
				if e != nil {
					t.Fatal(e)
				}
				defer func() {
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
				}()
				tx, e := db.Begin()
				if e != nil {
					t.Fatal(e)
				}
				defer tx.Rollback()
				fn(&directoryTx{Tx: tx, a: &access{home: home}, head: 1})
				if e = tx.Commit(); e != nil {
					t.Fatal(e)
				}
			}
			unchanged := func(d *directoryTx) {
				t.Helper()
				var descriptor string
				if e := d.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived=? AND seq=1", id, archived).Scan(&descriptor); e != nil || descriptor != string(raw) || isDir(path) != tc.existing {
					t.Fatalf("archive changed: %s %v", descriptor, e)
				}
			}
			phase(func(d *directoryTx) {
				if _, e := d.Exec(`CREATE TABLE workspaces(id TEXT PRIMARY KEY,cwd TEXT,project TEXT,archived TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE projects(id TEXT PRIMARY KEY,root TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE directory_state(head INTEGER);
 INSERT INTO directory_state VALUES(1);`); e != nil {
					t.Fatal(e)
				}
				if !tc.managed {
					if _, e := d.Exec(`INSERT INTO projects VALUES('p',?,1,'{"projectId":"p","projectDisplayName":"Sample"}')`, path); e != nil {
						t.Fatal(e)
					}
				}
				if _, e := d.Exec("INSERT INTO workspaces VALUES(?,?,?,?,1,?)", id, path, project, archived, string(raw)); e != nil {
					t.Fatal(e)
				}
			})
			phase(func(d *directoryTx) {
				out, e := d.run(directoryRequest{Type: "workspace.recovery.inspect.request", WorkspaceID: id})
				if e != nil {
					t.Fatal(e)
				}
				state := out["state"].(result)
				if tc.action == "" {
					if state["reason"] != "workspace_directory_missing" {
						t.Fatal(state)
					}
				} else if state["action"] != tc.action || state["branch"] != tc.preview {
					t.Fatal(state)
				}
			})
			phase(func(d *directoryTx) {
				unchanged(d)
				out, e := d.run(directoryRequest{Type: "workspace.recovery.restore.request", WorkspaceID: id})
				if e != nil || out["accepted"] != (tc.action != "") {
					t.Fatal(out, e)
				}
			})
			phase(func(d *directoryTx) {
				if tc.action == "" {
					unchanged(d)
					return
				}
				w, e := d.loadWorkspace(id)
				if e != nil {
					t.Fatal(e)
				}
				if b, ok := w["branch"]; !ok || b != nil || w["id"] != id || w["workspaceDirectory"] != path || w["projectId"] != project || w["name"] != "Sample" {
					t.Fatal(w)
				}
				if entries, e := os.ReadDir(path); e != nil || len(entries) != 0 {
					t.Fatal(entries, e)
				}
			})
		})
	}
}
