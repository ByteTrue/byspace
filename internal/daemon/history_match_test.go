package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHistoryMatch(t *testing.T) {
	for query, want := range map[string]int{
		"audit ledger":     historyWord,
		"LEDGER  invoices": historyWord,
		"invo":             historyWord,
		"nvoi":             historyInside, "invcs": historyScattered,
		"auidt": historyScattered,
		"aduit": historyScattered,
		"auid":  historyScattered,
		"audi":  historyWord,
		"auxt":  historyMiss, "xyz": historyMiss, "invoces": historyScattered,
		"invoiecs": historyScattered,
		"invaixes": historyScattered,
		"ledginv":  historyMiss,
	} {
		got := historyClass(strings.Fields(strings.ToLower(query)), "Quarterly ledger", "Invoices audit")
		if got != want {
			t.Errorf("%q: got %d want %d", query, got, want)
		}
	}
}

func TestHistoryArchiveScope(t *testing.T) {
	a, err := openAccess(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	seed := func(sql string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{"alpha", "beta", "gamma"} {
		w, _ := json.Marshal(result{"id": id, "name": id, "background": i == 2})
		seed("INSERT INTO workspaces VALUES(?,?,NULL,NULL,?,?)", id, "test", i+1, string(w))
	}
	for i, title := range []string{"Invoices audit", "Receipts review", "Hidden payroll", "Invoices beta", "Internal billing"} {
		id := string(rune('a' + i))
		workspace := "alpha"
		if i == 3 {
			workspace = "beta"
		}
		snap := result{"id": id, "workspaceId": workspace, "provider": "codex", "title": title, "createdAt": "2024", "updatedAt": "2026", "archivedAt": "2025", "background": i == 2, "internal": i == 4}
		if i == 1 {
			snap["lastUserMessageAt"] = "2025"
		}
		raw, _ := json.Marshal(snap)
		seed("INSERT INTO agents VALUES(?,?,?,?)", id, workspace, i+1, string(raw))
	}
	r := agentRead{Type: "fetch_agent_history_request", Search: "auidt alpha"}
	r.Filter.ArchivedOnly = true
	check := func(n int) {
		t.Helper()
		out, e := a.agentList(r)
		if e != nil || len(out["entries"].([]result)) != n {
			t.Fatal(out, e)
		}
	}
	check(1)
	r.Filter.WorkspaceID = "alpha"
	check(0)
	r.Search = "billing"
	check(0)
	r.Search = "invoices"
	check(1)
	seed("UPDATE workspaces SET archived='2026'")
	check(0)
	tx, e := a.db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx, a: a}
	q := directoryRequest{Limit: 1}
	list := func(n int, more bool) []result {
		t.Helper()
		out, e := d.archiveList(q)
		if e != nil || len(out["workspaces"].([]result)) != n || out["hasMore"] != more {
			t.Fatal(out, e)
		}
		return out["workspaces"].([]result)
	}
	// Equal archive times use ascending workspace IDs. Check the latest
	// conversation on alpha before advancing past it.
	first := list(1, true)[0]
	if first["workspaceId"] != "alpha" {
		t.Fatal("archive tie order")
	}
	if first["agents"].([]result)[0]["id"] != "b" {
		t.Fatal("latest must use last user message")
	}
	q.Before = &struct{ ArchivedAt, WorkspaceID string }{"2026", "alpha"}
	if list(1, false)[0]["workspaceId"] != "beta" {
		t.Fatal("archive cursor order")
	}
	q.IncludeBackground = true
	q.Before = &struct{ ArchivedAt, WorkspaceID string }{"2026", "beta"}
	if list(1, false)[0]["workspaceId"] != "gamma" {
		t.Fatal("background inclusion")
	}
	q.Before = nil
	q.WorkspaceID = "alpha"
	q.Query = "auidt alpha"
	heads := list(1, false)[0]["agents"].([]result)
	if len(heads) != 2 || heads[0]["id"] != "b" || heads[1]["id"] != "a" {
		t.Fatal(heads)
	}
	for _, q.Query = range []string{"audit review", "payroll", "billing", "beta"} {
		list(0, false)
	}
}
