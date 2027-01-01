package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPiImportTitle(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "test")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const fixture = `{"type":"session","id":"fixture","cwd":"local","version":3}
{"type":"session_info","name":"First"}
{"type":"message","id":"user","message":{"role":"user","content":"First prompt"}}
{"type":"session_info","name":"  Explicit name  ","id":"label","parentId":"user"}
{"type":"session_info","name":"Generated","autoTitle":true}
{"type":"session_info","name":" "}
`
	if err := os.WriteFile(filepath.Join(dir, "fixture.jsonl"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"local", "other"} {
		list, _, _, err := localToolHistory(context.Background(), filepath.Dir(dir), "pi", cwd, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		rows := array(list["data"])
		if cwd == "other" {
			if len(rows) != 0 {
				t.Fatal("unrelated directory included")
			}
			continue
		}
		if len(rows) != 1 || object(rows[0])["title"] != "Explicit name" || object(rows[0])["preview"] != "First prompt" {
			t.Fatal(rows)
		}
	}
}

func TestPiListingScope(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	a := &access{db: db}
	if _, err = db.Exec("CREATE TABLE workspaces(cwd TEXT, archived TEXT); INSERT INTO workspaces VALUES('current',NULL),('current',NULL),('other',NULL),('closed','2025')"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "synthetic")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"current", "other", "closed", "unknown"} {
		header, _ := json.Marshal(result{"type": "session", "cwd": cwd, "id": cwd})
		last, _ := json.Marshal(result{"type": "message", "id": "last", "parentId": "first", "message": result{"role": "user", "content": strings.Repeat("花", 170)}})
		body := string(header) + "\n" + `{"type":"message","id":"first","message":{"role":"user","content":"Green   house"}}` + "\n" + string(last)
		if err = os.WriteFile(filepath.Join(dir, cwd+".jsonl"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	scope, err := a.activeHistoryDirs("")
	if err != nil || len(scope) != 2 || !scope["current"] || !scope["other"] {
		t.Fatal(scope, err)
	}
	list, items, file, err := localToolHistory(context.Background(), filepath.Dir(dir), "pi", "", "", scope)
	if err != nil || len(array(list["data"])) != 2 || len(items) != 0 || file != "" {
		t.Fatal(list, err)
	}
	for _, entry := range array(list["data"]) {
		row := object(entry)
		if !scope[str(row["cwd"])] || row["id"] != row["cwd"] || row["firstPreview"] != "Green house" || row["lastPreview"] != strings.Repeat("花", 160) {
			t.Fatal(row)
		}
	}
	if _, _, _, err = localToolHistory(context.Background(), filepath.Dir(dir), "pi", "", "current", scope); err == nil {
		t.Fatal("scope accepted for import")
	}
	if _, _, _, err = localToolHistory(context.Background(), filepath.Dir(dir), "opencode", "", "", scope); err == nil {
		t.Fatal("scope accepted for another provider")
	}
	if _, err = db.Exec("UPDATE workspaces SET archived='2026' WHERE cwd='other'"); err != nil {
		t.Fatal(err)
	}
	fresh, err := a.activeHistoryDirs("")
	if err != nil || fresh["other"] || !fresh["current"] {
		t.Fatal(fresh, err)
	}
}

func TestMissingDefaultListing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, cliErr := codexCommand(context.Background(), t.TempDir(), t.TempDir(), "app-server")
	_, piErr := new(access).toolPath("pi", providerTool{id: "pi", label: "Pi", argv: []string{"pi"}}, nil)
	for _, err := range []error{cliErr, piErr} {
		if !emptyDefaultListing(err, false, false) || emptyDefaultListing(err, true, false) || emptyDefaultListing(err, false, true) || emptyDefaultListing(os.ErrPermission, false, false) || emptyDefaultListing(os.ErrNotExist, false, false) {
			t.Fatalf("only the unconfigured missing CLI should yield an empty listing: %v", err)
		}
	}
}

func TestImportOwnership(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	a := &access{db: db}
	a.sessions.instances = result{"alias": result{"extends": "codex", "enabled": false}}
	if _, err = db.Exec(`CREATE TABLE workspaces(id TEXT,descriptor TEXT);
 INSERT INTO workspaces VALUES('fg','{}'),('bg','{"background":true}');
 CREATE TABLE agents(id TEXT,workspace TEXT,snapshot TEXT);
 INSERT INTO agents VALUES
 ('a','fg','{"provider":"codex","archivedAt":"then","persistence":{"sessionId":"restore"}}'),
 ('b','fg','{"provider":"alias","background":true,"archivedAt":"then","persistence":{"sessionId":"hidden"}}'),
 ('c','bg','{"provider":"codex","archivedAt":"then","persistence":{"sessionId":"hidden-workspace"}}'),
 ('d','fg','{"provider":"pi","persistence":{"sessionId":"different"}}');
 CREATE TABLE visible_rows(agent TEXT,entry TEXT);
 INSERT INTO visible_rows VALUES('d','{"item":{"type":"provider_switch","fromProvider":"alias","fromSessionId":"previous"}}');`); err != nil {
		t.Fatal(err)
	}
	owned, err := a.ownedThreads("codex")
	if err != nil || len(owned) != 3 || !owned["previous"] || !owned["hidden"] || !owned["hidden-workspace"] {
		t.Fatal(owned, err)
	}
}
