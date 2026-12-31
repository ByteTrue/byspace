package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Only temporary synthetic folders are visible to ordinary discovery in these tests.
func localDirectorySandbox(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	if _, err := exec.LookPath("git"); err == nil {
		t.Fatal("expected no Git executable")
	}
	if got, err := os.UserHomeDir(); err != nil || got != home {
		t.Fatal("synthetic home required")
	}
	return home
}

func TestLocalDirectoryCaseRename(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows file identity")
	}
	localDirectorySandbox(t)
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const original = "docs/Readme.txt"
	if err = root.WriteFile(original, []byte("sample\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile("docs/other.txt", []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := root.Lstat(original)
	if err != nil {
		t.Fatal(err)
	}
	rename := func(from, to string) (string, error) {
		return changeEntry(root, fileRequest{Type: "fs.entry.rename.request", Cwd: folder, Path: from, Name: to})
	}
	if _, err = rename(original, "other.txt"); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, expected string }{{original, "sample\r\n"}, {"docs/other.txt", "other"}} {
		if bytes, err := root.ReadFile(tc.name); err != nil || string(bytes) != tc.expected {
			t.Fatal("conflict changed contents", err)
		}
	}
	// An ordinary Windows reader holds the file without delete sharing.
	held, err := os.Open(filepath.Join(folder, original))
	if err != nil {
		t.Fatal(err)
	}
	_, busyErr := rename(original, "README.txt")
	held.Close()
	if busyErr == nil {
		t.Fatal("expected a sharing violation")
	}
	if data, e := root.ReadFile(original); e != nil || string(data) != "sample\r\n" {
		t.Fatal("failed rename lost original", e)
	}
	if _, err = rename(original, "README.txt"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(folder, "docs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != "README.txt" {
		t.Fatal("on-disk spelling not updated", entries)
	}
	reopened, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after, err := reopened.Lstat("docs/README.txt")
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("file identity changed", err)
	}
	if b, err := reopened.ReadFile("docs/README.txt"); err != nil || string(b) != "sample\r\n" {
		t.Fatal("contents changed", err)
	}
}

func TestLocalDirectoryOpen(t *testing.T) {
	localDirectorySandbox(t)
	for _, tc := range []struct {
		name   string
		bg     bool
		second string
		want   string
	}{
		{"recentWrite", false, "2026-04-02T00:00:00Z", "w_b"},
		{"latestBackground", true, "2026-04-02T00:00:00Z", "w_b"},
		{"tie", true, "2026-04-01T00:00:00Z", "w_a"},
		{"unknownTime", false, "invalid", "w_b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Project A")
			file := filepath.Join(t.TempDir(), "records.db")
			db, e := sql.Open("sqlite3", file)
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			headExec(t, db, `CREATE TABLE workspaces(id TEXT PRIMARY KEY,cwd TEXT,project TEXT,archived TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE projects(id TEXT PRIMARY KEY,root TEXT,seq INTEGER,descriptor TEXT); CREATE TABLE directory_state(head INTEGER); INSERT INTO directory_state VALUES(4);`)
			p, _ := json.Marshal(result{"projectId": "p", "projectRootPath": root, "projectDisplayName": "Example"})
			headExec(t, db, "INSERT INTO projects VALUES('p',?,1,?)", root, string(p))
			seed := func(id, at string, seq int, bg bool, archived any) {
				w, _ := json.Marshal(result{"id": id, "projectId": "p", "workspaceDirectory": root, "projectRootPath": root, "createdAt": at, "background": bg, "name": id, "status": "done"})
				headExec(t, db, "INSERT INTO workspaces VALUES(?,?,'p',?,?,?)", id, root, archived, seq, string(w))
			}
			seed("w_b", "2026-04-01T00:00:00Z", 1, false, nil)
			seed("w_a", tc.second, 2, false, nil)
			count := 3
			seed("archived", "2025-01-01T00:00:00Z", 4, false, "2026-01-01")
			if tc.bg {
				seed("hidden", "2024-01-01T00:00:00Z", 3, true, nil)
				count++
			}
			open := func(db *sql.DB, missing bool) {
				t.Helper()
				tx, e := db.Begin()
				if e != nil {
					t.Fatal(e)
				}
				defer tx.Rollback()
				d := directoryTx{Tx: tx}
				out, e := d.run(directoryRequest{Type: "open_project_request", Cwd: root, localWorkspaceLookup: true})
				if e != nil {
					t.Fatal(e)
				}
				if missing {
					if out["errorCode"] != "directory_not_found" || out["workspace"] != nil {
						t.Fatal(out)
					}
				} else if got := object(out["workspace"])["id"]; got != tc.want {
					t.Errorf("got %v want %s", got, tc.want)
				}
				var n int
				if e = tx.QueryRow("SELECT count(*) FROM workspaces").Scan(&n); e != nil || n != count || len(d.changes) > 0 {
					t.Fatal("unexpected mutation", n, e)
				}
				if e = tx.Commit(); e != nil {
					t.Fatal(e)
				}
			}
			open(db, true)
			if e = os.Mkdir(root, 0700); e != nil {
				t.Fatal(e)
			}
			open(db, false)
			if e = db.Close(); e != nil {
				t.Fatal(e)
			}
			reopened, e := sql.Open("sqlite3", file)
			if e != nil {
				t.Fatal(e)
			}
			defer reopened.Close()
			open(reopened, false)
			// Explicit recovery stays separate from opening a visible directory.
			if tc.name == "latestBackground" {
				tx, e := reopened.Begin()
				if e != nil {
					t.Fatal(e)
				}
				defer tx.Rollback()
				d := directoryTx{Tx: tx, head: 4}
				out, e := d.run(directoryRequest{Type: "workspace.recovery.restore.request", WorkspaceID: "archived"})
				if e != nil || out["accepted"] != true {
					t.Fatal(out, e)
				}
				if e = tx.Commit(); e != nil {
					t.Fatal(e)
				}
				tc.want = "archived"
				open(reopened, false)
			}
		})
	}
}

func TestLocalDirectorySuggestions(t *testing.T) {
	home := localDirectorySandbox(t)
	if err := os.Mkdir(filepath.Join(home, "Sample"), 0700); err != nil {
		t.Fatal(err)
	}
	a := &access{}
	for _, query := range []string{"", "  "} {
		out, err := a.directory(nil, directoryRequest{Type: "directory_suggestions_request", Query: query})
		if err != nil || out["error"] != nil || len(out["directories"].([]string)) != 0 || len(out["entries"].([]result)) != 0 {
			t.Errorf("blank query %q must be empty, got %v %v", query, out, err)
		}
	}
	root := t.TempDir()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a.home, a.db = home, db
	headExec(t, db, "CREATE TABLE workspaces(cwd TEXT,archived TEXT)")
	headExec(t, db, "INSERT INTO workspaces VALUES(?,NULL)", root)
	if err = os.Mkdir(filepath.Join(root, "Notes"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "Notes", "alpha.txt"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query, mode string
		files       bool
		want        []string
	}{
		{"", "", true, []string{"Notes"}}, {"notes", "", false, []string{"Notes"}}, {".txt", "suffix", true, []string{"Notes/alpha.txt"}}, {".txt", "suffix", false, nil},
	} {
		out, e := a.directory(nil, directoryRequest{Type: "directory_suggestions_request", Cwd: root, Query: tc.query, MatchMode: tc.mode, IncludeFiles: tc.files})
		if e != nil || out["error"] != nil {
			t.Fatal(e, out)
		}
		var names []string
		for _, v := range out["entries"].([]result) {
			names = append(names, str(v["path"]))
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("query %q got %v want %v", tc.query, names, tc.want)
		}
	}
}
