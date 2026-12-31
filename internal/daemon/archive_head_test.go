package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func headFixture(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE workspaces(id TEXT PRIMARY KEY,project TEXT,archived TEXT,descriptor TEXT);
 CREATE TABLE agents(id TEXT PRIMARY KEY,workspace TEXT,seq INTEGER,snapshot TEXT);
 CREATE TABLE projects(id TEXT PRIMARY KEY,descriptor TEXT);
 INSERT INTO projects VALUES('p','{"projectDisplayName":"Example"}');`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func headExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, e := db.Exec(q, args...); e != nil {
		t.Fatal(e)
	}
}

func seedHead(t *testing.T, db *sql.DB, id string, background bool, at any) {
	t.Helper()
	raw, _ := json.Marshal(result{"id": id, "projectId": "p", "name": "Shared", "background": background})
	headExec(t, db, "INSERT INTO workspaces VALUES(?,'p',?,?)", id, at, string(raw))
}

func seedSummary(t *testing.T, db *sql.DB, id, workspace string, seq int, patch result) {
	t.Helper()
	s := result{"id": id, "title": "Example", "provider": "pi", "createdAt": "2026-01-01T00:00:00Z", "archivedAt": "2026-02-01T00:00:00Z"}
	for k, v := range patch {
		s[k] = v
	}
	b, _ := json.Marshal(s)
	headExec(t, db, "INSERT INTO agents VALUES(?,?,?,?)", id, workspace, seq, string(b))
}

func readHead(t *testing.T, db *sql.DB, workspace string) archivePage {
	t.Helper()
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx}
	page, e := d.archivePage(workspace)
	if e != nil {
		t.Fatal(e)
	}
	return page
}

func TestLocalArchiveHeadBoundary(t *testing.T) {
	db := headFixture(t)
	const at = "2026-02-01T00:00:00Z"
	for i := 0; i < 101; i++ {
		seedHead(t, db, fmt.Sprintf("w%03d", i), false, at)
		seedHead(t, db, fmt.Sprintf("z%03d", i), true, at)
	}
	seedHead(t, db, "active", false, nil)
	headExec(t, db, "INSERT INTO workspaces VALUES('gone','missing',?,'{}')", at)
	page := readHead(t, db, "")
	if !page.older || len(page.items) != 200 || page.items[99]["workspaceId"] != "w099" || page.items[199]["workspaceId"] != "z099" {
		t.Fatal("head cut")
	}
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx}
	out, e := d.archiveList(directoryRequest{Limit: 100, Before: &struct{ ArchivedAt, WorkspaceID string }{at, "w099"}})
	if e != nil || len(out["workspaces"].([]result)) != 1 || out["workspaces"].([]result)[0]["workspaceId"] != "w100" {
		t.Fatal(out, e)
	}
}

func TestLocalArchiveHeadTitles(t *testing.T) {
	db := headFixture(t)
	seedHead(t, db, "w", false, "2026-02-01T00:00:00Z")
	for i := 0; i < 49; i++ {
		seedSummary(t, db, fmt.Sprint(i), "w", i, nil)
	}
	seedSummary(t, db, "hidden", "w", 200, result{"background": true})
	seedSummary(t, db, "hidden2", "w", 201, result{"internal": true})
	seedSummary(t, db, "newest", "w", 100, result{"title": nil})
	page := readHead(t, db, "")
	labels := page.items[0]["agents"].([]result)
	if page.cut || page.older || len(labels) != 50 || labels[0]["id"] != "newest" {
		t.Fatal(page)
	}
	seedSummary(t, db, "extra", "w", 50, nil)
	page = readHead(t, db, "")
	if !page.cut || page.older || len(page.items[0]["agents"].([]result)) != 50 {
		t.Fatal(page)
	}
}

func TestLocalArchiveHeadPassive(t *testing.T) {
	db := headFixture(t)
	seedHead(t, db, "a", false, nil)
	seedHead(t, db, "b", true, nil)
	for i := 0; i < 101; i++ {
		seedSummary(t, db, fmt.Sprintf("a%03d", i), "a", i, nil)
	}
	seedSummary(t, db, "01", "a", 111, result{"labels": result{parentAgentLabel: "parent"}})
	seedSummary(t, db, "02", "a", 112, result{"archivedAt": nil})
	seedSummary(t, db, "03", "a", 113, result{"background": true})
	seedSummary(t, db, "04", "a", 114, result{"internal": true})
	seedSummary(t, db, "05", "b", 115, result{"background": true})
	page := readHead(t, db, "a")
	if !page.older || len(page.items) != 100 || page.items[0]["id"] != "a000" || page.items[99]["id"] != "a099" {
		t.Fatal(page)
	}
	if p := readHead(t, db, "b"); p.older || len(p.items) != 1 || p.items[0]["id"] != "05" {
		t.Fatal(p)
	}
	if p := readHead(t, db, "missing"); len(p.items) > 0 {
		t.Fatal(p)
	}
	v := archiveView{workspace: "a"}
	v.replace(page)
	before := v.head
	headExec(t, db, "UPDATE agents SET snapshot=json_set(snapshot,'$.archivedAt',NULL) WHERE id='a000'")
	next := readHead(t, db, "a")
	if !v.replace(next) || next.older || v.replace(next) {
		t.Fatal("100-row transition")
	}
	diff := v.delta(before)
	up, gone := diff["upserts"].([]result), diff["removals"].([]result)
	if len(up) != 1 || up[0]["value"].(result)["id"] != "a100" || len(gone) != 1 || gone[0]["id"] != "a000" || v.meta["complete"] != true {
		t.Fatal(diff)
	}
	headExec(t, db, "UPDATE workspaces SET archived='2026' WHERE id='a'")
	if p := readHead(t, db, "a"); len(p.items) > 0 {
		t.Fatal(p)
	}
}

func TestLocalArchiveHeadDelta(t *testing.T) {
	for _, workspace := range []string{"", "w"} {
		db := headFixture(t)
		if workspace == "" {
			seedHead(t, db, "w", false, "2026-02-01T00:00:00Z")
		} else {
			seedHead(t, db, "w", false, nil)
			seedSummary(t, db, "s", "w", 1, nil)
		}
		topic := "archive:" + workspace
		p := peer{queue: make(chan outbound, 5), subscriptions: map[string]string{"sub": topic}}
		a := access{db: db}
		v := archiveView{workspace: workspace}
		refresh := func() {
			t.Helper()
			if e := a.readArchiveView(&p, topic, &v); e != nil {
				t.Fatal(e)
			}
		}
		refresh()
		cursor := archiveCursor{v.epoch, v.head}
		if len(v.items) != 1 || v.reply(nil)["snapshot"] == nil {
			t.Fatal(v)
		}
		logWire := func(kind string, data result) {
			b, _ := json.Marshal(result{"type": kind, "payload": data})
			t.Log("WIRE", string(b))
		}
		prefix := "workspace.archive"
		if workspace != "" {
			prefix = "agent.archive"
		}
		snap := v.reply(nil)
		snap["requestId"] = "read"
		logWire(prefix+".sync.response", snap)
		refresh()
		if len(p.queue) != 0 || v.head != cursor.AfterSeq || len(v.reply(&cursor)["delta"].(result)["upserts"].([]result)) != 0 {
			t.Fatal("duplicate update")
		}
		if workspace == "" {
			headExec(t, db, "UPDATE workspaces SET archived=NULL")
		} else {
			headExec(t, db, "UPDATE agents SET snapshot=json_set(snapshot,'$.archivedAt',NULL)")
		}
		refresh()
		refresh()
		if len(p.queue) != 1 || len(v.items) != 0 {
			t.Fatal("missing or duplicate removal")
		}
		event := (<-p.queue).frame["message"].(result)
		b, _ := json.Marshal(event)
		t.Log("WIRE", string(b))
		removal := event["payload"].(result)
		if removal["prevSeq"] != cursor.AfterSeq || removal["seq"] != v.head || len(removal["event"].(result)["removals"].([]result)) != 1 {
			t.Fatal(event)
		}
		delta := v.reply(&cursor)
		delta["requestId"] = "resume"
		logWire(prefix+".sync.response", delta)
		if len(delta["delta"].(result)["removals"].([]result)) != 1 {
			t.Fatal(delta)
		}
		if workspace == "" {
			headExec(t, db, "UPDATE workspaces SET archived='2026-03-01T00:00:00Z'")
		} else {
			headExec(t, db, "UPDATE agents SET snapshot=json_set(snapshot,'$.archivedAt','2026-03-01T00:00:00Z')")
		}
		refresh()
		if len(p.queue) != 1 || len(v.delta(cursor.AfterSeq)["upserts"].([]result)) != 1 || len(v.removed) != 0 {
			t.Fatal(v)
		}
		delete(p.subscriptions, "sub")
		if p.holdsArchive(topic) {
			t.Fatal("released")
		}
		fresh := archiveView{workspace: workspace}
		db.SetMaxIdleConns(0)
		if e := a.readArchiveView(&p, topic, &fresh); e != nil {
			t.Fatal(e)
		}
		if fresh.reply(&cursor)["sync"].(result)["reason"] != "epoch_changed" || len(fresh.items) != 1 {
			t.Fatal("cold snapshot")
		}
	}
}
