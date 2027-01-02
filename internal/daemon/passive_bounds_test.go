package daemon

import (
	"database/sql"
	"encoding/json"
	_ "github.com/ncruces/go-sqlite3/driver"
	"reflect"
	"testing"
)

func TestTimelineReceiptPreservesPayload(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	headExec(t, db, `CREATE TABLE agents(id TEXT PRIMARY KEY,snapshot TEXT);
 CREATE TABLE agent_events(agent TEXT,seq INTEGER,entry TEXT);
 CREATE TABLE agent_rows(agent TEXT,anchor INTEGER,seq INTEGER,entry TEXT);
 INSERT INTO agents VALUES('qa','{}');
 INSERT INTO agent_events VALUES
 ('qa',1,'{"item":{"type":"user_message","messageId":"a","number":9007199254740993}}'),
 ('qa',2,'{"item":{"type":"user_message","messageId":"b"},"turnId":"original"}');
 INSERT INTO agent_rows SELECT agent,seq,seq,entry FROM agent_events;`+rewindSchema+`
 INSERT INTO prompt_turns VALUES('qa','a','joined'),('qa','b','ignored');`)
	a := &access{db: db}
	for _, projection := range []string{"canonical", "projected"} {
		page, err := a.timeline(agentRead{AgentID: "qa", Projection: projection, WholeTurns: true})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(page["entries"])
		var rows []struct {
			TurnID string
			Item   struct{ Number int64 }
		}
		if err != nil || json.Unmarshal(data, &rows) != nil || len(rows) != 2 ||
			rows[0].TurnID != "joined" || rows[0].Item.Number != 9007199254740993 || rows[1].TurnID != "original" {
			t.Errorf("%s changed original data: %s", projection, data)
		}
	}
}

func TestTimelineCountAfterAppendAndRewind(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	headExec(t, db, `CREATE TABLE agents(id TEXT PRIMARY KEY,snapshot TEXT);
 CREATE TABLE agent_events(agent TEXT,seq INTEGER,entry TEXT);
 CREATE TABLE agent_rows(agent TEXT,anchor INTEGER,seq INTEGER,entry TEXT);
 INSERT INTO agents VALUES('qa','{}');
 INSERT INTO agent_events VALUES('qa',1,'{}'),('qa',2,'{}');
 INSERT INTO agent_rows VALUES('qa',1,2,'{}');`+rewindSchema)
	a := &access{db: db}
	check := func(view string, count, first int) {
		t.Helper()
		page, err := a.timeline(agentRead{AgentID: "qa", Projection: view, Limit: 1})
		if err != nil || page["totalCount"] != count || object(page["window"])["minSeq"] != first {
			t.Fatal(view, page, err)
		}
	}
	check("projected", 1, 1)
	check("canonical", 2, 1)
	check("projected", 1, 1)
	headExec(t, db, `INSERT INTO agent_events VALUES('qa',3,'{}');
 INSERT INTO agent_rows VALUES('qa',3,3,'{}');`)
	check("projected", 2, 1)
	headExec(t, db, `INSERT INTO rewinds VALUES('qa',4,1);`)
	check("projected", 0, 0)
	check("canonical", 0, 0)
}

func TestPassiveTimelineBounds(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	// Independent, immutable fixtures model the page before and after row 2 spans sequence 3.
	_, err = db.Exec(`CREATE TABLE agents(id TEXT,snapshot TEXT);
 CREATE TABLE timeline_sequence(agent TEXT,seq INTEGER);
 CREATE TABLE visible_rows(agent TEXT,anchor INTEGER,seq INTEGER,entry TEXT);
 CREATE TABLE prompt_turns(agent TEXT,message TEXT,turn TEXT);
 CREATE TABLE rewinds(agent TEXT,seq INTEGER,first INTEGER);
 INSERT INTO agents VALUES('pair','{}'),('span','{}'),('empty','{}');
 INSERT INTO timeline_sequence VALUES('pair',2),('span',3);
 INSERT INTO visible_rows VALUES ('pair',1,1,'[1]'),('pair',2,2,'[2]'),
 ('span',1,1,'[1]'),('span',2,3,'[2,3]');
 PRAGMA query_only=ON;`)
	if err != nil {
		t.Fatal(err)
	}
	a := &access{db: db}
	for _, tc := range []struct {
		name, id, dir string
		seq, limit    int
		rows          string
		start, end    int
		older, newer  bool
	}{
		{"afterEnd", "pair", "after", 2, 2, "[]", 0, 0, true, false},
		{"beforeStart", "pair", "before", 1, 2, "[]", 0, 0, false, true},
		{"expanded", "span", "after", 2, 2, "[[2,3]]", 3, 3, true, false},
		{"first", "pair", "after", 0, 1, "[[1]]", 1, 1, false, true},
		{"next", "pair", "", 1, 1, "[[2]]", 2, 2, true, false},
		{"prior", "pair", "before", 2, 1, "[[1]]", 1, 1, false, true},
		{"tail", "pair", "tail", 0, 2, "[[1],[2]]", 1, 2, false, false},
		{"empty", "empty", "tail", 0, 2, "[]", 0, 0, false, false},
		{"spanEnd", "span", "after", 3, 2, "[]", 0, 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page, e := a.timeline(agentRead{AgentID: tc.id, Direction: tc.dir, Cursor: timelineCursor{Epoch: tc.id, Seq: tc.seq}, Limit: tc.limit})
			if e != nil {
				t.Fatal(e)
			}
			cursor := func(n int) any {
				if n == 0 {
					return nil
				}
				return result{"epoch": tc.id, "seq": n}
			}
			b, e := json.Marshal(page["entries"])
			t.Logf("rows=%s cursors=%v/%v older=%v newer=%v", b, page["startCursor"], page["endCursor"], page["hasOlder"], page["hasNewer"])
			if e != nil || string(b) != tc.rows || !reflect.DeepEqual(page["startCursor"], cursor(tc.start)) || !reflect.DeepEqual(page["endCursor"], cursor(tc.end)) || page["hasOlder"] != tc.older || page["hasNewer"] != tc.newer {
				t.Fail()
			}
		})
	}
}
