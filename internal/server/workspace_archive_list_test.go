package server

import (
	"slices"
	"testing"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestWorkspaceArchiveListScopesRowsBeforePaging(t *testing.T) {
	f := newSessionScopeFixture(t)
	const archivedAt = "2026-12-01T10:00:00Z"
	const title = "Duplicate name"
	for _, ws := range []store.WorkspaceRecord{f.workspaceA, f.workspaceB} {
		ws.Title = stringPtrForScope(title)
		ws.ArchivedAt = stringPtrForScope(archivedAt)
		if err := f.srv.store.UpsertWorkspace(ws); err != nil {
			t.Fatal(err)
		}
	}
	page := func(conn *websocket.Conn, id string, before any) map[string]any {
		t.Helper()
		request := map[string]any{
			"type": "workspace.archive.list.request", "requestId": id,
			"limit": 1, "query": title,
		}
		if before != nil {
			request["before"] = before
		}
		sendSessionFrame(t, f.ctx, conn, request)
		kind, payload := readSessionResponseForTestRequest(t, f.ctx, conn, id)
		if kind != "workspace.archive.list.response" {
			t.Fatalf("archive list response = %s %+v", kind, payload)
		}
		return payload
	}

	expected := []string{f.workspaceA.WorkspaceID, f.workspaceB.WorkspaceID}
	slices.Sort(expected)
	first := page(f.ownerWS, "owner-first", nil)
	if rows := scopeIDs(first["workspaces"], "workspaceId"); !slices.Equal(rows, expected[:1]) || first["nextCursor"] == nil {
		t.Fatalf("first page = %+v, want first matching workspace %q and a cursor", first, expected[0])
	}
	second := page(f.ownerWS, "owner-second", first["nextCursor"])
	if rows := scopeIDs(second["workspaces"], "workspaceId"); !slices.Equal(rows, expected[1:]) || second["nextCursor"] != nil {
		t.Fatalf("second page = %+v, want last matching workspace %q without a cursor", second, expected[1])
	}
	scoped := page(f.scopedWS, "scoped-first", nil)
	if rows := scopeIDs(scoped["workspaces"], "workspaceId"); !slices.Equal(rows, []string{f.workspaceA.WorkspaceID}) || scoped["nextCursor"] != nil {
		t.Fatalf("scoped page = %+v, want only %q without a cursor", scoped, f.workspaceA.WorkspaceID)
	}
}

func TestWorkspaceArchiveListOrdinarySearch(t *testing.T) {
	f := newSessionScopeFixture(t)
	ws := f.workspaceA
	ws.ArchivedAt = stringPtrForScope("2026-12-01T10:00:00Z")
	ws.Title = stringPtrForScope("Payments")
	save := func() {
		t.Helper()
		if err := f.srv.store.UpsertWorkspace(ws); err != nil {
			t.Fatal(err)
		}
	}
	save()
	add := func(id, title string, hidden, background bool) {
		a := f.agentA
		a.ID = id
		a.Title = stringPtrForScope(title)
		a.CreatedAt = "2001-01-01T00:00:00Z"
		a.LastUserMessageAt = nil
		a.Internal = hidden
		a.Background = background
		if err := f.srv.store.UpsertAgent(a); err != nil {
			t.Fatal(err)
		}
	}
	add("old", "Reconciliation", false, false)
	add("internal", "Invisible", true, false)
	add("background", "Invisible", false, true)
	list := func(id, key, q string) []any {
		t.Helper()
		sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "workspace.archive.list.request", "requestId": id, "workspaceId": key, "query": q, "limit": 20})
		_, payload := readSessionResponseForTestRequest(t, f.ctx, f.scopedWS, id)
		return payload["workspaces"].([]any)
	}
	for _, test := range []struct{ id, key, q string }{
		{"partial", ws.WorkspaceID[:3], ""}, {"hidden", ws.WorkspaceID, "Invisible"}, {"other", f.workspaceB.WorkspaceID, ""},
	} {
		if rows := list(test.id, test.key, test.q); len(rows) != 0 {
			t.Fatalf("%s: %+v", test.id, rows)
		}
	}
	rows := list("typo", ws.WorkspaceID, "paymnets reconciliation")
	if len(rows) != 1 {
		t.Fatalf("query: %+v", rows)
	}
	row := rows[0].(map[string]any)
	if row["agentCount"] != float64(2) || !slices.Equal(scopeIDs(row["agents"], "id"), []string{f.agentA.ID, "old"}) {
		t.Fatalf("agent summary: %+v", row)
	}
	ws.Background = true
	save()
	if rows := list("hidden-workspace", ws.WorkspaceID, ""); len(rows) != 0 {
		t.Fatalf("background: %+v", rows)
	}
}

func TestArchiveSearchAgentPreview(t *testing.T) {
	ws := store.WorkspaceRecord{WorkspaceID: "ws_ordinary"}
	if heads, ok := archiveSearchAgents("quarterly", "Quarterly planning", "Roadmap", ws, nil); !ok || heads == nil || len(heads) != 0 {
		t.Fatalf("empty workspace: %v %+v", ok, heads)
	}
	used := "2026-12-01T10:00:00Z"
	agents := []*store.AgentRecord{{ID: "latest", CreatedAt: "2024-01-01T10:00:00Z", LastUserMessageAt: &used}}
	for _, id := range []string{"f", "b", "e", "a", "d", "c"} {
		agents = append(agents, &store.AgentRecord{ID: id, Title: stringPtrForScope("Reconciliation"), CreatedAt: "2026-01-01T10:00:00Z"})
	}
	heads, ok := archiveSearchAgents("reconciliation", "Payments", "Roadmap", ws, agents)
	var ids []string
	for _, agent := range heads {
		ids = append(ids, agent.ID)
	}
	if !ok || !slices.Equal(ids, []string{"latest", "a", "b", "c", "d"}) {
		t.Fatalf("preview: %v %v", ok, ids)
	}
}
