package daemon

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocalWorkspaceFetchContract(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	seedLocalRow(t, d, "b", "Archived", "done", 2)
	if _, err := d.Exec("UPDATE workspaces SET archived='2026' WHERE id='b'"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, id string
		found    bool
		reason   any
	}{
		{"exact", "a", true, nil}, {"trim", " \ta\n ", true, nil}, {"empty", "", false, "workspaceId is required"}, {"spaces", " \t ", false, "workspaceId is required"}, {"missing", "absent", false, nil}, {"archived", "b", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, e := d.run(directoryRequest{Type: "fetch_workspace_request", WorkspaceID: tc.id, localWorkspaceLookup: true})
			if e != nil {
				t.Fatal(e)
			}
			w, present := out["workspace"]
			reason, hasError := out["error"]
			if !present || !hasError || reason != tc.reason || tc.found != (w != nil) {
				t.Fatalf("found=%t reason=%v", w != nil, reason)
			}
			if tc.found && object(w)["id"] != "a" {
				t.Fatal("wrong workspace")
			}
		})
	}
}

func TestLocalWorkspaceFetchFailure(t *testing.T) {
	a, _ := attentionFixture(t)
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := a.directory(nil, directoryRequest{Type: "fetch_workspace_request", WorkspaceID: "w", localWorkspaceLookup: true})
	if out != nil || err == nil || err.Error() != "fetch_workspace_failed: Failed to fetch workspace" {
		t.Fatal(out, err)
	}
}

// A private, synthetic SQLite file with only the directory and passive
// snapshot tables. No sessions, providers, peers or notification handlers.
func attentionFixture(t *testing.T) (*access, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "attention.db")
	a := reopenAttention(t, file)
	headExec(t, a.db, `CREATE TABLE directory_state(generation TEXT,head INTEGER);
 INSERT INTO directory_state VALUES('local',1);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,cwd TEXT,project TEXT,archived TEXT,seq INTEGER,descriptor TEXT);
 INSERT INTO workspaces VALUES('w','synthetic',NULL,NULL,1,'{"id":"w","workspaceDirectory":"synthetic","status":"done"}');
 CREATE TABLE agents(id TEXT PRIMARY KEY, workspace TEXT, seq INTEGER, snapshot TEXT);
 CREATE VIEW agent_directory AS SELECT id,seq FROM agents;`)
	return a, file
}

func reopenAttention(t *testing.T, file string) *access {
	t.Helper()
	db, e := sql.Open("sqlite3", file)
	if e != nil {
		t.Fatal(e)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return &access{db: db}
}

func seedAttention(t *testing.T, a *access, id, at string, patch result) {
	t.Helper()
	s := result{"id": id, "workspaceId": "w", "status": "idle", "updatedAt": at, "requiresAttention": false}
	for k, v := range patch {
		s[k] = v
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	headExec(t, a.db, "INSERT INTO agents VALUES(?,?,1,?)", id, s["workspaceId"], string(b))
}

func TestLocalWorkspaceUnreadParent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parent any
		want   string
	}{
		{"noLabel", nil, "latest"}, {"missing", "gone", "latest"}, {"empty", "", "latest"}, {"blank", "  ", "latest"}, {"otherWorkspace", "outside", "latest"},
		{"sameWorkspace", "older", "older"}, {"trimmedParent", " older ", "older"}, {"self", "latest", "older"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := attentionFixture(t)
			seedAttention(t, a, "older", "2026-01-01", nil)
			if tc.name == "otherWorkspace" {
				headExec(t, a.db, `INSERT INTO workspaces VALUES('other','synthetic',NULL,NULL,2,'{"id":"other","workspaceDirectory":"synthetic","status":"done"}')`)
				seedAttention(t, a, "outside", "2026-01-03", result{"workspaceId": "other"})
			}
			labels := result{}
			if tc.parent != nil {
				labels[parentAgentLabel] = tc.parent
			}
			seedAttention(t, a, "latest", "2026-01-02", result{"labels": labels})
			got, e := a.changeAttention("w", true)
			if e != nil || !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("marked %v, want %s, err %v", got, tc.want, e)
			}
		})
	}
}

func TestLocalWorkspaceUnreadPersistence(t *testing.T) {
	a, file := attentionFixture(t)
	for _, id := range []string{"b", "a"} {
		seedAttention(t, a, id, "2026-02-01", result{"status": "closed", "labels": result{parentAgentLabel: "missing"}})
	}
	seedAttention(t, a, "old", "2026-01-01", result{"status": "error"})
	seedAttention(t, a, "busy", "2026-03-01", result{"status": "running"})
	seedAttention(t, a, "child", "2026-03-02", result{"labels": result{parentAgentLabel: "busy"}})
	seedAttention(t, a, "archived", "2026-03-01", result{"archivedAt": "2026-03-02"})
	seedAttention(t, a, "hidden", "2026-03-01", result{"background": true})
	seedAttention(t, a, "internal", "2026-03-01", result{"internal": true})
	seedAttention(t, a, "pending", "2026-03-01", result{"pendingPermissions": []string{"pending"}})
	seedAttention(t, a, "one", "2026-03-01", result{"labels": result{parentAgentLabel: "two"}})
	seedAttention(t, a, "two", "2026-03-01", result{"labels": result{parentAgentLabel: "one"}})
	for _, id := range []string{"a", "b", "old"} {
		got, err := a.changeAttention("w", true)
		if err != nil || !slices.Equal(got, []string{id}) {
			t.Fatalf("want %s, got %v %v", id, got, err)
		}
	}
	if got, err := a.changeAttention("w", true); err == nil || len(got) != 0 {
		t.Fatal("no eligible records left")
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a = reopenAttention(t, file)
	var count int
	if e := a.db.QueryRow("SELECT COUNT(*) FROM agents WHERE workspace='w' AND json_extract(snapshot,'$.requiresAttention')=1 AND json_extract(snapshot,'$.attentionReason')='finished'").Scan(&count); e != nil || count != 3 {
		t.Fatal(count, e)
	}
	got, e := a.changeAttention("w", false)
	slices.Sort(got)
	if e != nil || !slices.Equal(got, []string{"a", "b", "old"}) {
		t.Fatal(got, e)
	}
	if err := a.db.Close(); err != nil {
		t.Fatal(err)
	}
	a = reopenAttention(t, file)
	if got, e = a.changeAttention("w", false); e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
}

func TestWorkspaceBackgroundInheritance(t *testing.T) {
	a, _ := attentionFixture(t)
	seedAttention(t, a, "agent", "2026-01-01", result{"background": true})
	seedAttention(t, a, "foreground", "2026-01-01", nil)
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	d := &directoryTx{Tx: tx}
	check := func(caller string, requested *bool, want bool) {
		t.Helper()
		got, err := d.workspaceBackground(directoryRequest{CallerAgentID: caller, Background: requested})
		if err != nil || got != want {
			t.Fatalf("caller %s got %v: %v", caller, got, err)
		}
	}
	visible, hidden := false, true
	check("agent", nil, true)
	check("agent", &visible, false)
	check("foreground", nil, false)
	check("foreground", &hidden, true)
	check("absent", nil, false)
	if _, err := tx.Exec(`UPDATE workspaces SET descriptor='{"background":true}' WHERE id='w'`); err != nil {
		t.Fatal(err)
	}
	check("foreground", nil, true)
	check("foreground", &visible, false)
}
