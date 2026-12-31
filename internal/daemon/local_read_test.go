package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// Use only stored text and snapshots, with no running session.
func storedText(t *testing.T, texts ...string) *access {
	t.Helper()
	a := ordinaryStore(t)
	seedSummary(t, a.db, "sample", "w", 1, result{"archivedAt": nil})
	headExec(t, a.db, `CREATE TABLE visible_rows(agent TEXT,anchor INTEGER,seq INTEGER,entry TEXT);
 CREATE TABLE prompt_turns(agent TEXT,message TEXT,turn TEXT);
 CREATE TABLE rewinds(agent TEXT,seq INTEGER,first INTEGER);
 CREATE VIEW timeline_sequence AS SELECT agent,seq FROM visible_rows;`)
	for i, v := range texts {
		role := "assistant_message"
		if strings.HasPrefix(v, "user:") {
			role = "user_message"
			v = v[5:]
		}
		raw, _ := json.Marshal(result{"seq": i + 1, "timestamp": "2026-01-01T00:00:00Z", "item": result{"type": role, "text": v}})
		headExec(t, a.db, "INSERT INTO visible_rows VALUES('sample',?,?,?)", i+1, i+1, string(raw))
	}
	reopenRead(t, a)
	return a
}
func reopenRead(t *testing.T, a *access) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "local.db")
	headExec(t, a.db, "VACUUM INTO ?", file)
	db, e := sql.Open("sqlite3", file)
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	a.db = db
}
func TestLocalReadWindow(t *testing.T) {
	a := storedText(t, "one", "two", "three", "four", "five", "six")
	for _, c := range []struct {
		dir        string
		seq, first int
	}{{"", 1, 2}, {"before", 5, 3}, {"after", 1, 2}, {"tail", 1, 5}, {"", 0, 1}, {"", -1, 5}} {
		r := agentRead{AgentID: "sample", Limit: 2, Direction: c.dir}
		if c.seq >= 0 {
			r.Cursor = timelineCursor{Epoch: "sample", Seq: c.seq}
		}
		o, e := a.timeline(r)
		if e != nil {
			t.Fatal(e)
		}
		rows := o["entries"].([]json.RawMessage)
		if len(rows) != 2 {
			t.Fatal(len(rows))
		}
		for i, b := range rows {
			var row struct{ Seq int }
			if json.Unmarshal(b, &row) != nil || row.Seq != c.first+i {
				t.Errorf("%+v got %d want %d", c, row.Seq, c.first+i)
			}
		}
	}
}
func TestLocalReadSearch(t *testing.T) {
	a := storedText(t, "A **bold** phrase &amp; more [label](hidden-link)\n\nNext block", "user:A **bold** phrase", "Code `**literal**`", "first\nsecond\n\nthird", "~~~\n**source**\n~~~", "# Header\nbody\n- **one**\n- two", "![alt](image.png) [visible](local/file)")
	for _, c := range []struct {
		q   string
		seq int
	}{{"a bold phrase", 1}, {"phrase & more", 1}, {"hidden-link", 0}, {"label Next", 0}, {"second third", 0}, {"**bold**", 2}, {"**literal**", 3}, {"first second", 4}, {"**source**", 5}, {"header body", 0}, {"one two", 0}, {"visible", 7}, {"image.png", 0}, {"alt", 0}, {"", 0}} {
		o, e := a.timelineIndex(agentRead{AgentID: "sample", Query: c.q})
		if e != nil {
			t.Fatal(e)
		}
		hits := o["locations"].([]result)
		if c.seq == 0 && len(hits) != 0 || c.seq != 0 && (len(hits) != 1 || hits[0]["seq"] != c.seq) {
			t.Errorf("%q got %v want seq %d", c.q, hits, c.seq)
		}
	}
	texts := make([]string, 201)
	for i := range texts {
		texts[i] = "word WORD word"
	}
	a = storedText(t, texts...)
	r := agentRead{AgentID: "sample", Query: "word"}
	for _, size := range []int{200, 1} {
		o, e := a.timelineIndex(r)
		if e != nil {
			t.Fatal(e)
		}
		hits := o["locations"].([]result)
		if len(hits) != size || hits[0]["count"] != 3 || hits[0]["seq"] != r.Cursor.Seq+1 {
			t.Fatal(len(hits))
		}
		if size == 200 {
			r.Cursor.Seq = o["nextCursor"].(int)
		} else if o["nextCursor"] != nil {
			t.Fatal(o["nextCursor"])
		}
	}
}
func TestLocalReadPrompts(t *testing.T) {
	s := strings.Repeat("中", 120)
	a := storedText(t, "ignore", "user:  first\n\t second ", "user: "+s, "user:"+s+"x", "user:   ")
	o, e := a.timelineIndex(agentRead{AgentID: "sample", Type: "agent.timeline.list_prompts.request"})
	if e != nil {
		t.Fatal(e)
	}
	p := o["prompts"].([]result)
	if len(p) != 4 {
		t.Fatal(len(p))
	}
	for i, w := range []string{"first second", s, strings.Repeat("中", 119) + "…", ""} {
		if p[i]["preview"] != w || p[i]["seq"] != i+2 {
			t.Errorf("preview %d mismatch", i)
		}
	}
}
func TestLocalReadDirectory(t *testing.T) {
	a := ordinaryStore(t)
	for i, p := range []result{
		{"status": "idle", "title": "Bravo"},
		{"status": "running", "title": "alpha"},
		{"status": "error", "title": "delta", "attentionReason": "error", "requiresAttention": true},
		{"status": "idle", "title": "Charlie", "pendingPermissions": []string{"pending"}},
		{"status": "initializing", "title": "echo"},
		{"status": "idle", "title": "fox", "waitingOn": 1},
		{"status": "idle", "title": "zz", "background": true},
	} {
		p["archivedAt"] = nil
		seedSummary(t, a.db, fmt.Sprint(i), "w", i+1, p)
	}
	reopenRead(t, a)
	for _, c := range []struct{ opts, want string }{
		{`"filter":{"requiresAttention":true}`, "2"},
		{`"filter":{"statuses":["idle"],"requiresAttention":false},"sort":[{"key":"title","direction":"asc"}]`, "035"},
		{`"sort":[{"key":"title","direction":"asc"}]`, "103245"},
		{`"sort":[{"key":"status_priority","direction":"asc"}]`, "321540"},
	} {
		r := agentRead{Type: "fetch_agents_request"}
		if e := json.Unmarshal([]byte("{"+c.opts+"}"), &r); e != nil {
			t.Fatal(e)
		}
		out, e := a.agentList(r)
		if e != nil {
			t.Fatal(e)
		}
		got := ""
		for _, row := range out["entries"].([]result) {
			got += str(object(row["agent"])["id"])
		}
		if got != c.want {
			t.Errorf("%s got %s want %s", c.opts, got, c.want)
		}
	}
	p := peer{account: "fixture", queue: make(chan outbound, 2)}
	if !a.agentFrame(&p, []byte(`{"type":"fetch_agents_request","requestId":"read","page":{"cursor":"bad"}}`)) || len(p.queue) != 1 {
		t.Fatal("response")
	}
	if out := (<-p.queue).frame["message"].(result)["payload"].(result); out["code"] != "invalid_cursor" {
		t.Errorf("bad cursor code %v", out["code"])
	}
	a = ordinaryStore(t)
	seedSummary(t, a.db, "private", "w", 202, result{"internal": true, "archivedAt": nil})
	seedSummary(t, a.db, "hidden", "w", 203, result{"background": true, "archivedAt": nil})
	for i := 0; i < 201; i++ {
		seedSummary(t, a.db, fmt.Sprintf("row%03d", i), "w", i+1, result{"archivedAt": nil})
	}
	reopenRead(t, a)
	r := agentRead{Type: "fetch_agents_request"}
	seen := map[string]bool{}
	for _, size := range []int{200, 1} {
		out, e := a.agentList(r)
		if e != nil {
			t.Fatal(e)
		}
		rows := out["entries"].([]result)
		if len(rows) != size {
			t.Fatalf("got %d want %d", len(rows), size)
		}
		for _, row := range rows {
			id := str(object(row["agent"])["id"])
			if seen[id] || !strings.HasPrefix(id, "row") {
				t.Fatal(id)
			}
			seen[id] = true
		}
		page := object(out["pageInfo"])
		if page["totalCount"] != 201 || page["hasMore"] != (size == 200) || str(page["prevCursor"]) != r.Page.Cursor {
			t.Fatal(page)
		}
		r.Page.Cursor = str(page["nextCursor"])
		if size == 200 {
			var mismatch agentRead
			if err := json.Unmarshal([]byte(`{"type":"fetch_agents_request","sort":[{"key":"title","direction":"asc"}]}`), &mismatch); err != nil {
				t.Fatal(err)
			}
			mismatch.Page.Cursor = r.Page.Cursor
			if _, err := a.agentList(mismatch); err != errDirectoryCursor {
				t.Fatal("changed sort", err)
			}
		}
	}
	if r.Page.Cursor != "" || len(seen) != 201 {
		t.Fatal(len(seen))
	}
}
