package server

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestTimelineSearchTextPagesOnlyTheAuthorizedAgent(t *testing.T) {
	f := newSessionScopeFixture(t)
	seed := func(record store.AgentRecord, prefix string, count int) store.AgentRecord {
		t.Helper()
		record.ProviderHistory = &store.ProviderHistory{}
		for index := 1; index <= count; index++ {
			record.ProviderHistory.Snapshot = append(record.ProviderHistory.Snapshot, sdk.TimelineEntry{
				Seq: index, Timestamp: record.UpdatedAt, Item: sdk.TimelineItem{
					Type: "user_message", MessageID: fmt.Sprintf("%s-%d", prefix, index),
					Text: fmt.Sprintf("%s %d", prefix, index),
				},
			})
		}
		if err := f.srv.store.UpsertAgent(record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	a := seed(f.agentA, "visible", 81)
	seed(f.agentB, "hidden", 1)
	const requestType = "agent.timeline.search_text.list.request"
	const responseType = "agent.timeline.search_text.list.response"
	expectScopedAccessDenied(t, f, map[string]any{
		"type": requestType, "requestId": "foreign", "agentId": f.agentB.ID,
	})
	read := func(id string, cursor any) map[string]any {
		t.Helper()
		req := map[string]any{"type": requestType, "requestId": id, "agentId": a.ID}
		if cursor != nil {
			req["cursor"] = cursor
		}
		sendSessionFrame(t, f.ctx, f.scopedWS, req)
		return readSessionResponseForRequest(t, f.ctx, f.scopedWS, responseType, id)
	}
	first := read("first", nil)
	rows, _ := first["rows"].([]any)
	if first["error"] != nil || len(rows) != 80 || first["nextCursor"] == nil {
		t.Fatalf("first page has %d rows, cursor %v, error %v", len(rows), first["nextCursor"], first["error"])
	}
	for index, row := range rows {
		if got := row.(map[string]any)["text"]; got != fmt.Sprintf("visible %d", index+1) {
			t.Fatalf("unexpected text at row %d: %v", index, got)
		}
	}
	last := read("last", first["nextCursor"])
	rows, _ = last["rows"].([]any)
	if last["error"] != nil || len(rows) != 1 || last["nextCursor"] != nil || rows[0].(map[string]any)["text"] != "visible 81" {
		t.Fatalf("last page: %+v", last)
	}
	seed(a, "visible", 80)
	stale := read("stale", first["nextCursor"])
	if stale["error"] != "Conversation changed during search" || len(stale["rows"].([]any)) != 0 || stale["nextCursor"] != nil {
		t.Fatalf("stale page: %+v", stale)
	}
}

func TestTimelineSearchTextDropsAnInFlightRevokedRead(t *testing.T) {
	srv, ctx, url := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	_, gate := seedPermission(t, srv, "worker")
	gate.SeedTimeline([]sdk.TimelineEntry{{
		Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "fixture", Text: "private fixture occurrence"},
	}})
	account, _, _, reader := createAccessTestAccountAndDevice(t, ctx, owner, url, "reader", []string{"workspace.read", "workspace.write"})
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	gate.timelineArmed.Store(true)
	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "agent.timeline.search_text.list.request", "requestId": "late", "agentId": "worker",
	})
	awaitSignal(t, gate.entered, "conversation search read")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.account.update.request", "requestId": "revoke", "accountId": account,
		"permissions": []string{"workspace.write"},
	})
	readSessionResponseForRequest(t, ctx, owner, "access.account.update.response", "revoke")
	release()
	for {
		_, data, err := reader.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := matchSessionFrame(data, "agent.timeline.search_text.list.response", ""); ok {
			t.Fatal("revoked search text reached the reader")
		}
		if denied, ok := matchSessionFrame(data, "rpc_error", ""); ok && denied["requestId"] == "late" {
			if denied["code"] != "access_denied" || strings.Contains(string(data), "private fixture occurrence") {
				t.Fatalf("expected a redacted access denial: %v", denied)
			}
			break
		}
	}
}
