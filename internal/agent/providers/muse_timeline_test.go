package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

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
