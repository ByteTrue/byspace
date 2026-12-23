package providers

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestMuseAppendedErrorHasRenderableTimestamp(t *testing.T) {
	s := &MuseSession{}
	entry := s.AppendTimelineItem(sdk.TimelineItem{Type: "assistant_message", Text: "[System Error] Failed"})
	if _, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err != nil {
		t.Fatalf("appended error cannot render: %+v", entry)
	}
	rows := s.Timeline()
	if len(rows) != 1 || rows[0].Timestamp != entry.Timestamp {
		t.Fatalf("appended error did not retain its timestamp: %+v", rows)
	}
}

func TestMuseItemEventsUseDaemonTimelineContract(t *testing.T) {
	s := &MuseSession{id: "m", activeTurnID: "turn-1", subs: map[int]func(map[string]any){}, timeline: []sdk.TimelineEntry{}}
	var events []map[string]any
	s.OnEvent(func(e map[string]any) { events = append(events, e) })
	s.applyMuseItem(map[string]any{"itemId": "tool-1", "kind": "toolCall", "tool": "read_file", "args": "{\"path\":\"a.go\"}", "status": "inProgress"})
	s.applyMuseItem(map[string]any{"itemId": "tool-1", "kind": "toolCall", "tool": "read_file", "args": "{\"path\":\"a.go\"}", "status": "completed", "visibleOutput": "ok"})
	if len(events) != 2 || events[0]["type"] != "byspace_stream_timeline" || events[1]["replace"] != true {
		t.Fatalf("events=%v", events)
	}
	first := events[0]
	if first["seq"] != 1 || first["turnId"] != "turn-1" {
		t.Fatalf("event=%v", first)
	}
	item := first["item"].(sdk.TimelineItem)
	if item.Type != "tool_call" || item.Status != "running" || item.CallID != "tool-1" {
		t.Fatalf("item=%+v", item)
	}
}

func TestMuseNativeItemsFoldByIdentityRevisionAndMapNestedRecords(t *testing.T) {
	s := &MuseSession{id: "m", activeTurnID: "turn-1", subs: map[int]func(map[string]any){}, timeline: []sdk.TimelineEntry{}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	items := []map[string]any{
		{"itemId": "assistant-1", "revision": 1, "kind": "agentMessage", "text": "hello", "recordedAt": "2026-05-01T00:00:00Z"},
		{"itemId": "assistant-1", "revision": 2, "kind": "agentMessage", "text": "hello world", "recordedAt": "2026-05-01T00:00:01Z"},
		{"itemId": "reason-1", "revision": 1, "kind": "reasoning", "summary": []any{"first", "second"}},
		{"itemId": "tool-1", "revision": 1, "kind": "toolCall", "tool": "apply_patch", "args": map[string]any{"patch": "*** Begin Patch"}, "status": "inProgress"},
		{"itemId": "tool-1", "revision": 2, "kind": "toolCall", "tool": "apply_patch", "args": map[string]any{"patch": "*** Begin Patch"}, "status": "completed", "result": map[string]any{"content": "patched"}, "visibleOutput": "patch applied"},
		{"itemId": "sub-1", "revision": 1, "kind": "subagent", "tool": "delegate", "status": "completed", "controlStatus": "resultReady", "visibleOutput": "child result"},
		{"itemId": "compact-1", "revision": 1, "kind": "compaction", "status": "completed", "trigger": "threshold", "preTokens": float64(90000)},
		{"itemId": "visible-1", "revision": 1, "kind": "notification", "level": "warning", "text": "visible notice"},
	}
	for _, item := range items {
		s.applyMuseItem(item)
	}
	// An older revision must not roll an existing row back.
	s.applyMuseItem(map[string]any{"itemId": "assistant-1", "revision": 1, "kind": "agentMessage", "text": "stale"})
	rows := s.Timeline()
	if len(rows) != len(items)-2 {
		t.Fatalf("rows=%d want %d: %+v", len(rows), len(items)-2, rows)
	}
	if rows[0].Item.Text != "hello world" || rows[0].Timestamp != "2026-05-01T00:00:01Z" {
		t.Fatalf("assistant row=%+v", rows[0])
	}
	if rows[1].Item.Type != "reasoning" || rows[1].Item.Text != "first\nsecond" {
		t.Fatalf("reasoning row=%+v", rows[1])
	}
	if rows[2].Item.Type != "tool_call" || rows[2].Item.Status != "completed" || rows[2].Item.Name != "apply_patch" || rows[2].Item.Detail == nil {
		t.Fatalf("tool row=%+v", rows[2])
	}
	if rows[3].Item.Type != "tool_call" || rows[3].Item.Status != "completed" {
		t.Fatalf("subagent row=%+v", rows[3])
	}
	if rows[4].Item.Type != "compaction" || rows[4].Item.Status != "completed" || rows[4].Item.Trigger != "threshold" {
		t.Fatalf("compaction row=%+v", rows[4])
	}
	if rows[5].Item.Type != "notification" || rows[5].Item.Message != "visible notice" {
		t.Fatalf("visible row=%+v", rows[5])
	}
}

func TestMuseDeltasUpdateIndexedReasoningTextAndToolOutput(t *testing.T) {
	s := &MuseSession{id: "m", activeTurnID: "turn-1", subs: map[int]func(map[string]any){}, timeline: []sdk.TimelineEntry{}}
	s.applyMuseItem(map[string]any{"itemId": "reason-1", "revision": 1, "kind": "reasoning", "summary": []any{"one", "three"}})
	s.applyMuseItem(map[string]any{"itemId": "text-1", "revision": 1, "kind": "agentMessage", "text": "answer "})
	s.applyMuseItem(map[string]any{"itemId": "tool-1", "revision": 1, "kind": "toolCall", "tool": "shell", "status": "inProgress", "visibleOutput": "before"})
	s.handleNotification("item/delta", map[string]any{"itemId": "reason-1", "field": "summary", "index": float64(1), "delta": "two "})
	s.handleNotification("item/delta", map[string]any{"itemId": "text-1", "field": "text", "delta": "done"})
	s.handleNotification("item/delta", map[string]any{"itemId": "tool-1", "field": "visibleOutput", "delta": " after"})
	rows := s.Timeline()
	if rows[0].Item.Text != "one\nthreetwo " {
		t.Fatalf("indexed reasoning=%q", rows[0].Item.Text)
	}
	if rows[1].Item.Text != "answer done" {
		t.Fatalf("assistant text=%q", rows[1].Item.Text)
	}
	if rows[2].Item.Detail == nil || !strings.Contains(fmt.Sprint(rows[2].Item.Detail), "before after") {
		t.Fatalf("tool output detail=%v", rows[2].Item.Detail)
	}
}
