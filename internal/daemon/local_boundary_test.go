package daemon

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func ordinaryStore(t *testing.T) *access {
	t.Helper()
	db, e := sql.Open("sqlite3", ":memory:")
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	headExec(t, db, `PRAGMA foreign_keys=ON;
 CREATE TABLE directory_state(generation TEXT,head INTEGER,project_head INTEGER,label_head INTEGER);
 INSERT INTO directory_state VALUES('g',0,0,0);
 CREATE TABLE projects(id TEXT PRIMARY KEY, root TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,cwd TEXT,project TEXT,archived TEXT,seq INTEGER,descriptor TEXT);
 INSERT INTO workspaces VALUES('w','/test',NULL,NULL,1,'{"id":"w","name":"Sample","workspaceDirectory":"/test"}');
 CREATE TABLE agent_directory(seq INTEGER);
 CREATE TABLE agents(id TEXT PRIMARY KEY,workspace TEXT,seq INTEGER,snapshot TEXT);
 CREATE TABLE checks(id TEXT REFERENCES projects(id) DEFERRABLE INITIALLY DEFERRED);`)
	return &access{db: db, data: accessData{Accounts: []account{{ID: "fixture", Permissions: []string{"workspace.read"}}}}}
}

func TestLocalProjectCommit(t *testing.T) {
	a := ordinaryStore(t)
	headExec(t, a.db, `CREATE TRIGGER fail_commit AFTER INSERT ON projects BEGIN INSERT INTO checks VALUES('absent'); END`)
	parent := t.TempDir()
	r := directoryRequest{Type: "project.create_directory.request", ParentPath: parent, Name: "empty"}
	out, e := a.directory(nil, r)
	path := filepath.Join(parent, r.Name)
	if e != nil || out["errorCode"] != "registration_failed" || out["project"] != nil || out["directoryPath"] != path {
		t.Errorf("response %v %v", out, e)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("empty folder retained")
	}
	var n int
	if err := a.db.QueryRow("SELECT count(*) FROM projects").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestLocalWorkspaceFailure(t *testing.T) {
	for _, failure := range []string{"read", "write", "commit", "begin"} {
		a := ordinaryStore(t)
		switch failure {
		case "read":
			headExec(t, a.db, "DROP TABLE workspaces")
		case "write":
			headExec(t, a.db, `CREATE TRIGGER stop BEFORE UPDATE ON workspaces BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`)
		case "commit":
			headExec(t, a.db, `CREATE TRIGGER stop AFTER UPDATE ON workspaces BEGIN INSERT INTO checks VALUES('absent'); END`)
		case "begin":
			a.db.Close()
		}
		for kind, field := range map[string]string{"title.set": "title", "pin.set": "pinnedAt", "metadata.update": "metadata"} {
			r := directoryRequest{Type: "workspace." + kind + ".request", WorkspaceID: "w", Title: "Test", Pinned: true}
			out, e := a.directory(nil, r)
			v, has := out[field]
			if e != nil || !has || v != nil || out["accepted"] != false || out["workspaceId"] != "w" || str(out["error"]) == "" {
				t.Errorf("%s %s: %v %v", failure, kind, out, e)
			}
		}
	}
}

func passiveRead(t *testing.T, a *access, extra string) result {
	t.Helper()
	p := peer{account: "fixture", queue: make(chan outbound, 2)}
	if !a.agentFrame(&p, []byte(`{"type":"fetch_agent_history_request","requestId":"read"`+extra+`}`)) || len(p.queue) != 1 {
		t.Fatal("missing response")
	}
	return (<-p.queue).frame["message"].(result)["payload"].(result)
}

func TestLocalHistoryCode(t *testing.T) {
	a := ordinaryStore(t)
	if out := passiveRead(t, a, `,"page":{"cursor":"bad"}`); out["code"] != "invalid_cursor" {
		t.Error(out)
	}
	headExec(t, a.db, "DROP TABLE agents")
	if out := passiveRead(t, a, `,"page":{"cursor":"bad"}`); out["code"] != "fetch_agent_history_failed" {
		t.Error(out)
	}
}

func TestLocalHistoryDefault(t *testing.T) {
	a := ordinaryStore(t)
	seedSummary(t, a.db, "past", "w", 1, nil)
	seedSummary(t, a.db, "now", "w", 2, result{"archivedAt": nil})
	seedSummary(t, a.db, "hidden", "w", 3, result{"internal": true})
	seedSummary(t, a.db, "bg", "w", 4, result{"background": true})
	seedSummary(t, a.db, "other", "unregistered", 5, nil)
	headExec(t, a.db, "INSERT INTO workspaces VALUES('old','/test',NULL,'2026',2,'{}')")
	seedSummary(t, a.db, "archived-workspace", "old", 6, nil)
	for extra, want := range map[string]string{
		"":                                    "now,past",
		`,"filter":{"workspaceId":"w"}`:       "now,past",
		`,"filter":{"includeArchived":false}`: "now",
		`,"filter":{"includeArchived":null}`:  "now",
		`,"filter":{"archivedOnly":true}`:     "past",
		`,"filter":{"includeArchived":true}`:  "now,past",
		`,"filter":{"workspaceId":"old"}`:     "",
	} {
		out := passiveRead(t, a, extra)
		rows, ok := out["entries"].([]result)
		var ids []string
		for _, row := range rows {
			ids = append(ids, str(object(row["agent"])["id"]))
		}
		slices.Sort(ids)
		if !ok || strings.Join(ids, ",") != want {
			t.Errorf("%s want %q got %v %v", extra, want, ids, out["code"])
		}
	}
}

func TestLocalOrderedMetadata(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Sample", "done", 1)
	patch := `{"k":null,"zfirst":"priority","a":[` + strings.Repeat(`"filler",`, 61) + `"last","overflow"],"issues":[{"title":"issuevalue"}]}`
	localRead(t, d, `{"type":"workspace.metadata.update.request","workspaceId":"a","patch":`+patch+`}`)
	localRead(t, d, `{"type":"workspace.title.set.request","workspaceId":"a","title":"Changed"}`)
	for word, want := range map[string]int{"priority": 1, "issuevalue": 1, "last": 1, "overflow": 0} {
		rows := localRead(t, d, `{"type":"fetch_workspaces_request","filter":{"query":"`+word+`"}}`)["entries"].([]result)
		if len(rows) != want {
			t.Errorf("%s %d want %d", word, len(rows), want)
		}
	}
}

func TestLocalNamePages(t *testing.T) {
	d := localDirectoryFixture(t)
	for i, name := range []string{"Zulu", "中国", "Éclair", "Apple", "北京", "alpha", "eclair", "重庆", "上海", "E\u0301clair"} {
		seedLocalRow(t, d, string(rune('a'+i)), name, "done", i+1)
	}
	for dir, want := range map[string]string{"asc": "fdgcjaibeh", "desc": "hebiacjgdf"} {

		var got, token string
		for i := 0; i < 6; i++ {
			out := localRead(t, d, `{"type":"fetch_workspaces_request","sort":[{"key":"name","direction":"`+dir+`"}],"page":{"limit":2,"cursor":"`+token+`"}}`)
			for _, w := range out["entries"].([]result) {
				got += str(w["id"])
			}
			token = str(out["pageInfo"].(result)["nextCursor"])
			if token == "" {
				break
			}
		}
		if got != want {
			t.Errorf("%s got %s want %s", dir, got, want)
		}
	}
}

func TestLocalOrphanPreview(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "A", "done", 1)
	seedLocalRow(t, d, "b", "B", "done", 2)
	if _, e := d.Exec("UPDATE workspaces SET archived='2026' WHERE id='b'"); e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"inspect.", "", "inspect."} {
		out := localRead(t, d, `{"type":"workspace.label.delete.`+kind+`request","name":"urgent"}`)
		if kind != "" && out["affectedWorkspaceCount"] != 2 || kind == "" && out["affectedWorkspaceCount"] != 0 {
			t.Errorf("%s %v", kind, out)
		}
	}
	if d.labelEvent != nil || len(d.changes) > 0 {
		t.Fatal("preview modified data")
	}
}
