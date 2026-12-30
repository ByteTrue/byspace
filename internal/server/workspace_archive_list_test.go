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
