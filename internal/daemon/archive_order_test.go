package daemon

import (
	"database/sql"
	"slices"
	"testing"

	_ "github.com/ncruces/go-sqlite3/driver"
)

// This fixture uses only in-memory metadata. The history table stays empty.
func TestArchiveWorkspaceOrder(t *testing.T) {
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
	if _, err = tx.Exec(`CREATE TABLE projects(id TEXT, descriptor TEXT);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY, project TEXT, archived TEXT, descriptor TEXT);
 CREATE TABLE agents(id TEXT,workspace TEXT,seq INTEGER,snapshot TEXT);
 INSERT INTO workspaces VALUES
 ('gamma',NULL,'2026','{"id":"gamma","name":"gamma","background":true}'),
 ('beta',NULL,'2026','{"id":"beta","name":"beta"}'),
 ('alpha',NULL,'2026','{"id":"alpha","name":"alpha"}')`); err != nil {
		t.Fatal(err)
	}
	d := directoryTx{Tx: tx}
	check := func(include bool, limit int, want ...string) {
		t.Helper()
		q := directoryRequest{Limit: limit, IncludeBackground: include}
		var got []string
		for len(got) < len(want) {
			page, err := d.archiveList(q)
			if err != nil {
				t.Fatal(err)
			}
			items := page["workspaces"].([]result)
			if len(items) != min(limit, len(want)-len(got)) {
				t.Fatal(page)
			}
			for _, item := range items {
				got = append(got, item["workspaceId"].(string))
				if len(item["agents"].([]result)) != 0 {
					t.Fatal(item)
				}
			}
			if page["hasMore"] != (len(got) < len(want)) {
				t.Fatal(page)
			}
			last := items[len(items)-1]
			q.Before = &struct{ ArchivedAt, WorkspaceID string }{last["archivedAt"].(string), last["workspaceId"].(string)}
		}
		t.Logf("include=%v limit=%d ids=%v", include, limit, got)
		if !slices.Equal(got, want) {
			t.Fatalf("got %v want %v", got, want)
		}
		tail, err := d.archiveList(q)
		if err != nil || tail["hasMore"] != false || len(tail["workspaces"].([]result)) != 0 {
			t.Fatal(tail, err)
		}
	}
	for _, limit := range []int{1, 2} {
		check(false, limit, "alpha", "beta")
		check(true, limit, "alpha", "beta", "gamma")
	}
	if _, err = tx.Exec("UPDATE workspaces SET archived='2027' WHERE id='beta'"); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{1, 2} {
		check(false, limit, "beta", "alpha")
		check(true, limit, "beta", "alpha", "gamma")
	}
}
