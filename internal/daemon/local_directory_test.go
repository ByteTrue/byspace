package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func localDirectoryFixture(t *testing.T) *directoryTx {
	t.Helper()
	d, _ := localDirectoryFixtureAt(t, ":memory:")
	return d
}

func localDirectoryFixtureAt(t *testing.T, path string) (*directoryTx, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	_, err = tx.Exec(`CREATE TABLE projects(id TEXT PRIMARY KEY,root TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,cwd TEXT,project TEXT,archived TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE workspace_labels(key TEXT PRIMARY KEY,name TEXT,color TEXT);
 CREATE TABLE directory_state(generation TEXT,head INTEGER,project_head INTEGER,label_head INTEGER);
 INSERT INTO directory_state VALUES('gen',0,0,0);
 INSERT INTO projects VALUES('p','/p',1,'{"projectId":"p","projectDisplayName":"Project","projectRootPath":"/p"}'),('q','/q',2,'{"projectId":"q"}'),('r','/r',3,'{"projectId":"r"}');`)
	if err != nil {
		t.Fatal(err)
	}
	return &directoryTx{Tx: tx, generation: "gen"}, db
}

func seedLocalRow(t *testing.T, d *directoryTx, id, name, status string, seq int) {
	t.Helper()
	w := result{"id": id, "name": name, "workspaceDirectory": "/p/sub", "projectId": "p", "status": status, "updatedAt": "2026-01-01T00:00:00.000Z", "labels": []string{"Urgent"}, "metadata": result{"k": []any{result{"v": "小组"}}}}
	b, _ := json.Marshal(w)
	if _, err := d.Exec("INSERT INTO workspaces VALUES(?,?,?,NULL,?,?)", id, "/p/sub", "p", seq, string(b)); err != nil {
		t.Fatal(err)
	}
	if int64(seq) > d.head {
		d.head = int64(seq)
	}
}

func localRead(t *testing.T, d *directoryTx, raw string) result {
	t.Helper()
	var r directoryRequest
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	out, err := d.run(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLocalWorkspaceDirectory(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "b", "alpha", "done", 2)
	seedLocalRow(t, d, "a", "Zulu", "needs_input", 1)
	seedLocalRow(t, d, "c", "alphabet", "waiting", 3)
	for _, row := range []struct{ args, want string }{
		{`"filter":{"query":"小组 urgent"}`, "abc"},
		{`"filter":{"query":"Zulu a"}`, "a"},
		{`"filter":{"query":"done"}`, ""},
		{`"filter":{"query":"sub"}`, "abc"},
		{`"filter":{"query":"小组 alpha"}`, "bc"},
		{`"filter":{"query":"小组 absent"}`, ""},
		{`"filter":{"projectId":" p "}`, "abc"},
		{`"sort":[{"key":"name","direction":"asc"}]`, "bca"},
		{`"sort":[{"key":"status_priority","direction":"asc"}]`, "acb"},
		{`"page":{"limit":2}`, "ab"},
	} {
		out := localRead(t, d, `{"type":"fetch_workspaces_request",`+row.args+`}`)
		got := ""
		for _, w := range out["entries"].([]result) {
			got += str(w["id"])
		}
		if got != row.want {
			t.Errorf("%s got %q want %q", row.args, got, row.want)
		}
	}
	out := localRead(t, d, `{"type":"fetch_workspaces_request","filter":{"projectId":"q"}}`)
	if p := out["emptyProjects"].([]result); len(p) != 1 || p[0]["projectId"] != "q" {
		t.Errorf("empty projects %v", p)
	}
}

func TestLocalWorkspaceCursor(t *testing.T) {
	for _, order := range []string{"", `,"sort":[{"key":"name","direction":"asc"}]`} {
		d := localDirectoryFixture(t)
		for i := 1; i <= 201; i++ {
			id := fmt.Sprintf("w%03d", i)
			seedLocalRow(t, d, id, id, "done", i)
		}
		out := localRead(t, d, `{"type":"fetch_workspaces_request"`+order+`}`)
		if len(out["entries"].([]result)) != 200 {
			t.Errorf("expected first 200")
		}
		first := localRead(t, d, `{"type":"fetch_workspaces_request","page":{"limit":1}`+order+`}`)
		cursor := str(first["pageInfo"].(result)["nextCursor"])
		if _, err := d.Exec("DELETE FROM workspaces WHERE id=?", first["entries"].([]result)[0]["id"]); err != nil {
			t.Fatal(err)
		}
		next := localRead(t, d, fmt.Sprintf(`{"type":"fetch_workspaces_request","page":{"limit":1,"cursor":%q}%s}`, cursor, order))
		if got := next["entries"].([]result)[0]["id"]; got != "w002" {
			t.Errorf("after deletion got %s", got)
		}
		var bad directoryRequest
		bad.Type = "fetch_workspaces_request"
		bad.Page.Cursor = cursor
		bad.Filter.Query = "example"
		if _, err := d.workspaces(bad); err == nil {
			t.Error("accepted incompatible cursor")
		}
		all := localRead(t, d, `{"type":"fetch_workspaces_request","sync":{}}`)
		if len(all["entries"].([]result)) != 200 {
			t.Error("sync must not page")
		}
	}
}

func TestLocalLabelCatalog(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	seedLocalRow(t, d, "b", "Beta", "done", 2)
	if _, err := d.Exec(`UPDATE workspaces SET archived='2026',descriptor=json_set(descriptor,'$.labels[0]','URGENT') WHERE id='b'; INSERT INTO workspace_labels VALUES('urgent','Urgent','red')`); err != nil {
		t.Fatal(err)
	}
	out := localRead(t, d, `{"type":"workspace.label.delete.inspect.request","name":"urgent"}`)
	if out["affectedWorkspaceCount"] != 2 {
		t.Errorf("inspect %v", out)
	}
	localRead(t, d, `{"type":"workspace.label.update.request","name":"Urgent","color":"red"}`)
	if d.labelHead != 0 {
		t.Error("no-op advanced head")
	}
	d.labelEvent = nil
	out = localRead(t, d, `{"type":"workspace.label.update.request","name":"Urgent","newName":"Priority"}`)
	if out["affectedWorkspaceCount"] != 2 {
		t.Errorf("rename %v", out)
	}
	delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":0}}`)
	if delta["sync"].(result)["mode"] != "changes" || len(delta["sync"].(result)["removals"].([]result)) != 1 {
		t.Errorf("delta %v", delta)
	}
	localRead(t, d, `{"type":"workspace.label.delete.request","name":"PRIORITY"}`)
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM workspaces WHERE json_array_length(descriptor,'$.labels')=0`).Scan(&n); err != nil || n != 2 {
		t.Errorf("deleted %d %v", n, err)
	}
	if !slices.Equal([]string{str(d.changes[0]["kind"]), str(d.changes[1]["kind"])}, []string{"upsert", "upsert"}) {
		t.Error("active updates only")
	}
}

func TestLocalDirectoryMetadata(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	for _, kind := range []string{"workspace.metadata.update.request", "workspace.title.set.request", "workspace.pin.set.request"} {
		out, err := d.workspace(directoryRequest{Type: kind, WorkspaceID: "gone"})
		if err != nil || out["accepted"] != false || out["error"] != "Workspace not found" {
			t.Errorf("%s missing row %v %v", kind, out, err)
		}
	}
	localRead(t, d, `{"type":"workspace.metadata.update.request","workspaceId":"a","patch":{"k":null,"n":42}}`)
	localRead(t, d, `{"type":"workspace.title.set.request","workspaceId":"a","title":"  新名称  "}`)
	localRead(t, d, `{"type":"workspace.pin.set.request","workspaceId":"a","pinned":true}`)
	w := localRead(t, d, `{"type":"fetch_workspace_request","workspaceId":"a"}`)["workspace"].(result)
	if w["name"] != "新名称" || w["pinnedAt"] == nil || len(w["metadata"].(result)) != 1 || !((workspaceFilter{Query: "42 新名称"}).matches(w)) {
		t.Fatal(w)
	}
	if _, err := d.Exec("UPDATE workspaces SET archived='2026' WHERE id='a'"); err != nil {
		t.Fatal(err)
	}
	if out := localRead(t, d, `{"type":"workspace.pin.set.request","workspaceId":"a","pinned":false}`); out["accepted"] != false {
		t.Fatal(out)
	}
}

func TestLocalLabelJournal(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	mutate := func(raw string) { d.labelEvent = nil; localRead(t, d, raw) }
	delta := func(seq int64) result {
		return localRead(t, d, fmt.Sprintf(`{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":%d}}`, seq))
	}
	mutate(`{"type":"workspace.label.assignment.set.request","workspaceId":"a","label":{"name":" New  one ","color":"red"},"assigned":true}`)
	mutate(`{"type":"workspace.label.delete.request","name":"new one"}`)
	out := delta(0)
	if len(out["labels"].([]result)) != 0 || len(out["sync"].(result)["removals"].([]result)) != 0 {
		t.Fatal(out)
	}
	mutate(`{"type":"workspace.label.assignment.set.request","workspaceId":"a","label":{"name":"B","color":"red"},"assigned":true}`)
	mutate(`{"type":"workspace.label.update.request","name":"b","color":"sky"}`)
	mutate(`{"type":"workspace.label.delete.request","name":"B"}`)
	if out = delta(3); len(out["sync"].(result)["removals"].([]result)) != 1 {
		t.Fatal(out)
	}
	for i := 0; i < 257; i++ {
		d.labelEvent = result{"kind": "remove", "name": fmt.Sprint(i)}
		if err := d.publishLabel(); err != nil {
			t.Fatal(err)
		}
	}
	if delta(5)["sync"].(result)["mode"] != "snapshot" || delta(6)["sync"].(result)["mode"] != "changes" {
		t.Fatal("journal boundary")
	}
	if _, err := d.Exec("DROP TABLE temp.label_changes"); err != nil {
		t.Fatal(err)
	}
	if delta(d.labelHead - 1)["sync"].(result)["mode"] != "snapshot" {
		t.Fatal("cold journal")
	}
}

func TestLocalProjectRename(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	for _, name := range []string{"  新项目  ", ""} {
		out := localRead(t, d, fmt.Sprintf(`{"type":"project.rename.request","projectId":"p","customName":%q}`, name))
		if out["accepted"] != true {
			t.Fatal(out)
		}
		w, err := d.loadWorkspace("a")
		if err != nil {
			t.Fatal(err)
		}
		if w["projectCustomName"] != out["customName"] || w["name"] != "Alpha" || w["projectId"] != "p" {
			t.Fatal(w)
		}
	}
}

func TestLocalArchiveList(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "同名", "done", 1)
	seedLocalRow(t, d, "b", "同名", "done", 2)
	if _, err := d.Exec("CREATE TABLE agents(id TEXT,workspace TEXT,snapshot TEXT,seq INTEGER);UPDATE workspaces SET archived='2026'"); err != nil {
		t.Fatal(err)
	}
	first := localRead(t, d, `{"type":"workspace.archive.list.request","query":"同名","limit":1}`)
	second := localRead(t, d, `{"type":"workspace.archive.list.request","query":"同名","limit":1,"before":{"archivedAt":"2026","workspaceId":"a"}}`)
	if first["hasMore"] != true || second["hasMore"] != false || first["workspaces"].([]result)[0]["workspaceId"] != "a" || second["workspaces"].([]result)[0]["workspaceId"] != "b" {
		t.Fatal(first, second)
	}
}

func TestLocalFileRevision(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &access{home: t.TempDir(), db: db}
	dir := t.TempDir()
	if _, err = db.Exec("CREATE TABLE workspaces(cwd TEXT,archived TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO workspaces(cwd) VALUES(?)", dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "plain.txt")
	if err = os.WriteFile(file, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	next := "新草稿\r\n"
	r := fileRequest{Cwd: dir, Path: "plain.txt", Content: &next}
	v := a.fileVersion(r)
	r.ExpectedRevision = str(v["revision"])
	r.ExpectedModifiedAt = str(v["modifiedAt"])
	if r.ExpectedRevision == "" {
		t.Fatal(v)
	}
	if err = os.WriteFile(file, []byte("two"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := a.saveFile(r)
	if err != nil || out["status"] != "conflict" {
		t.Fatal(out, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "two" {
		t.Fatal(got, err)
	}
	v = out["version"].(result)
	r.ExpectedRevision = str(v["revision"])
	r.ExpectedModifiedAt = str(v["modifiedAt"])
	if out, err = a.saveFile(r); err != nil || out["status"] != "written" {
		t.Fatal(out, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != next {
		t.Fatal(got, err)
	}
}

// This test only calls the passive, filtered history read on an in-memory directory.
func TestLocalPassiveHistory(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE directory_state(generation TEXT);INSERT INTO directory_state VALUES('g');
 CREATE TABLE agent_directory(seq INTEGER);
 CREATE TABLE workspaces(id TEXT,archived TEXT,cwd TEXT,descriptor TEXT);
 INSERT INTO workspaces VALUES('a',NULL,'/a','{"name":"Alpha"}');
 CREATE TABLE agents(id TEXT,workspace TEXT,seq INTEGER,snapshot TEXT);`)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"a", "b", "c"} {
		raw, _ := json.Marshal(result{"id": id, "title": "记录 " + id, "archivedAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z"})
		if _, err := db.Exec("INSERT INTO agents VALUES(?,?,?,?)", id, "a", i+1, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	a := access{db: db}
	var r agentRead
	if err = json.Unmarshal([]byte(`{"type":"fetch_agent_history_request","filter":{"workspaceId":"a","archivedOnly":true},"search":"记录","sort":[{"key":"archived_at","direction":"desc"}],"page":{"limit":1}}`), &r); err != nil {
		t.Fatal(err)
	}
	out, err := a.agentList(r)
	if err != nil {
		t.Fatal(err)
	}
	first := str(out["entries"].([]result)[0]["agent"].(result)["id"])
	if first != "a" {
		t.Errorf("tie order got %s", first)
	}
	r.Page.Cursor = str(out["pageInfo"].(result)["nextCursor"])
	if _, err = db.Exec("DELETE FROM agents WHERE id=?", first); err != nil {
		t.Fatal(err)
	}
	out, err = a.agentList(r)
	if err != nil {
		t.Fatal(err)
	}
	if got := out["entries"].([]result)[0]["agent"].(result)["id"]; got != "b" {
		t.Errorf("second got %s", got)
	}
	r.Page.Cursor = "bad"
	if _, err = a.agentList(r); err == nil {
		t.Error("bad cursor accepted")
	}
}

func TestLocalProjectFolder(t *testing.T) {
	d := localDirectoryFixture(t)
	// Registration must fail on the first lookup, before any checkout inspection.
	if _, err := d.Exec("DROP TABLE projects"); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	r := directoryRequest{Type: "project.create_directory.request", ParentPath: parent, Name: " padded"}
	out, err := d.run(r)
	if err != nil || out["errorCode"] != "invalid_name" {
		t.Errorf("name %v %v", out, err)
	}
	r.Name = "taken"
	path := filepath.Join(parent, r.Name)
	if err = os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	out, err = d.run(r)
	if err != nil || out["errorCode"] != "directory_exists" || out["directoryPath"] != path {
		t.Errorf("existing %v %v", out, err)
	}
	r.Name = "new project"
	out, err = d.run(r)
	if err == nil || out["errorCode"] != "registration_failed" || out["directoryPath"] != filepath.Join(parent, r.Name) {
		t.Fatal("expected registration failure")
	}
	if _, e := os.Stat(filepath.Join(parent, r.Name)); !os.IsNotExist(e) {
		t.Error("registration left an empty folder")
	}
	if !isDir(path) {
		t.Error("existing directory changed")
	}
}
