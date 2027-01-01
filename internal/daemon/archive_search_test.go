package daemon

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
)

func TestArchiveSearchUnicodePages(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// All archive times tie. In e, the two tokens belong to distinct titles.
	if _, err = tx.Exec(`CREATE TABLE projects(id TEXT,descriptor TEXT);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,project TEXT,archived TEXT,descriptor TEXT);
 CREATE TABLE agents(id TEXT,workspace TEXT,seq INTEGER,snapshot TEXT);
 INSERT INTO projects VALUES('p','{"projectDisplayName":"ος"}');
 INSERT INTO workspaces VALUES
 ('i',NULL,'2026','{"id":"i","name":"Review"}'),
 ('h',NULL,'2026','{"id":"h","name":"Notes"}'),
 ('g',NULL,'2026','{"id":"g","name":"Review","branch":"ος"}'),
 ('f',NULL,'2026','{"id":"f","name":"Design"}'),
 ('e',NULL,'2026','{"id":"e","name":"Notes"}'),
 ('d',NULL,'2026','{"id":"d","name":"Review"}'),
 ('c',NULL,'2026','{"id":"c","name":"İz"}'),
 ('b','p','2026','{"id":"b","name":"Notes","projectId":"p"}'),
 ('a',NULL,'2026','{"id":"a","name":"ΟΣ"}');
 INSERT INTO agents VALUES
 ('e1','e',1,'{"title":"ος","provider":"fixture"}'),
 ('e2','e',2,'{"title":"Review","provider":"fixture"}'),
 ('d1','d',1,'{"title":"ΟΣ","provider":"fixture"}'),
 ('d2','d',2,'{"title":"Notes","provider":"fixture"}');`); err != nil {
		t.Fatal(err)
	}
	d := directoryTx{Tx: tx}
	for _, tc := range []struct {
		name, query, want string
		limit             int
	}{
		{"final", "ος", "abdeg", 9}, {"upper", "ΟΣ", "abdeg", 9}, {"dot", "i\u0307z", "c", 9},
		{"multiFinal", "review ος", "dg", 9}, {"multiUpper", "review ΟΣ", "dg", 9},
		{"plain", "iz", "c", 9}, {"typo", "desgin", "f", 9}, {"single", "review", "d/e/g/i", 1}, {"pairs", "review", "de/gi", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := directoryRequest{Query: tc.query, Limit: tc.limit}
			var pages []string
			for {
				page, err := d.archiveList(q)
				if err != nil {
					t.Fatal(err)
				}
				rows := page["workspaces"].([]result)
				if len(rows) == 0 {
					if page["hasMore"] != false {
						t.Fatal(page)
					}
					break
				}
				if len(pages) >= 9 || len(rows) > q.Limit {
					t.Fatal(page)
				}
				var ids string
				for _, row := range rows {
					ids += str(row["workspaceId"])
					if row["workspaceId"] == "d" && strings.Contains(tc.want, "d") && tc.query != "review" {
						heads := row["agents"].([]result)
						if len(heads) != 2 || heads[0]["id"] != "d2" || heads[1]["id"] != "d1" {
							t.Fatal(heads)
						}
					}
				}
				pages = append(pages, ids)
				if page["hasMore"] != (len(pages) < len(strings.Split(tc.want, "/"))) {
					t.Errorf("hasMore: %v", page["hasMore"])
				}
				last := rows[len(rows)-1]
				q.Before = &struct{ ArchivedAt, WorkspaceID string }{str(last["archivedAt"]), str(last["workspaceId"])}
			}
			got := strings.Join(pages, "/")
			t.Logf("query=%q got=%q want=%q final page empty", tc.query, got, tc.want)
			if got != tc.want {
				t.Fail()
			}
		})
	}
}
