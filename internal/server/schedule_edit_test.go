package server

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/schedule"
)

func TestScheduleEditConflictOverWebSocket(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	srv.schedules.Stop()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	srv.schedules = schedule.NewService(home, schedule.Hooks{Now: func() time.Time { return now }})
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(host.URL, "http") + "/ws"
	a, b := dialOpenSession(t, ctx, url, "author-a"), dialOpenSession(t, ctx, url, "author-b")
	request := func(ws *websocket.Conn, op, id string, fields map[string]any, want string) map[string]any {
		t.Helper()
		fields["type"] = "schedule." + op + ".request"
		fields["requestId"] = id
		sendSessionFrame(t, ctx, ws, fields)
		kind, payload := readSessionResponseForTestRequest(t, ctx, ws, id)
		if kind != want {
			t.Fatalf("%s: got %s %v, want %s", id, kind, payload, want)
		}
		return payload
	}
	create := request(a, "create", "create", map[string]any{
		"name": "Original", "prompt": "read me", "runOnCreate": false, "maxRuns": 3,
		"cadence": map[string]any{"type": "cron", "expression": "0 9 * * 1", "timezone": "Asia/Shanghai"},
		"target":  map[string]any{"type": "new-agent", "config": map[string]any{"provider": "mock", "cwd": t.TempDir(), "archiveOnFinish": false}},
	}, "schedule.create.response")["schedule"].(map[string]any)
	id := create["id"]
	inspect := func(ws *websocket.Conn, key string) map[string]any {
		return request(ws, "inspect", key, map[string]any{"scheduleId": id}, "schedule.inspect.response")["schedule"].(map[string]any)
	}
	first, second := inspect(a, "read-a"), inspect(b, "read-b")
	if first["name"] != "Original" || !reflect.DeepEqual(first, second) {
		t.Fatalf("different initial reads: %v, %v", first, second)
	}
	winner := request(a, "update", "save-a", map[string]any{"scheduleId": id, "name": "Newer edit", "expectedRevision": first["revision"]}, "schedule.update.response")["schedule"].(map[string]any)
	conflict := request(b, "update", "save-b", map[string]any{"scheduleId": id, "name": "Stale edit", "maxRuns": nil, "expectedRevision": second["revision"]}, "rpc_error")
	if conflict["code"] != "schedule_edit_conflict" || conflict["requestType"] != "schedule.update.request" || conflict["schedule"] != nil {
		t.Fatalf("conflict: %v", conflict)
	}
	reopened := inspect(dialOpenSession(t, ctx, url, "reopen"), "read-new")
	if winner["name"] != "Newer edit" || winner["revision"] == first["revision"] || !reflect.DeepEqual(winner, reopened) {
		t.Fatalf("winner: %v, reopened: %v", winner, reopened)
	}

	request(b, "update", "missing-base", map[string]any{"scheduleId": id, "name": "blind"}, "rpc_error")
	sibling := request(a, "create", "another", map[string]any{
		"prompt": "sibling", "runOnCreate": false, "cadence": create["cadence"], "target": create["target"],
	}, "schedule.create.response")["schedule"].(map[string]any)
	mismatch := request(a, "update", "wrong-record", map[string]any{"scheduleId": sibling["id"], "expectedRevision": winner["revision"], "name": "wrong"}, "rpc_error")
	if mismatch["code"] != "schedule_edit_conflict" {
		t.Fatalf("sibling: %v", mismatch)
	}
	// Start both writes before reading replies. The fixture clock never advances.
	clients := map[*websocket.Conn]string{a: "one", b: "two"}
	for client, key := range clients {
		sendSessionFrame(t, ctx, client, map[string]any{"type": "schedule.update.request", "requestId": key, "scheduleId": id, "expectedRevision": winner["revision"], "name": key})
	}
	var saved map[string]any
	conflicts := 0
	for client, key := range clients {
		kind, payload := readSessionResponseForTestRequest(t, ctx, client, key)
		switch {
		case kind == "rpc_error" && payload["code"] == "schedule_edit_conflict":
			conflicts++
		case kind == "schedule.update.response":
			saved = payload["schedule"].(map[string]any)
			if saved["name"] != key || saved["updatedAt"] != winner["updatedAt"] {
				t.Fatalf("same tick result: %v", saved)
			}
		default:
			t.Fatalf("unexpected result: %s %v", kind, payload)
		}
	}
	if conflicts != 1 || !reflect.DeepEqual(saved, inspect(a, "read-winner")) {
		t.Fatalf("conflicts: %d, saved: %v", conflicts, saved)
	}
}
