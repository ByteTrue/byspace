package pi

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestParallelToolUpdatesAdvanceLiveAndHistoryTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, events := newEventSession(t)
		s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
		s.SeedTimeline([]TimelineEntry{{Seq: 1796, Item: TimelineItem{Type: "user_message", Text: "check"}}})
		s.handleRawEvent(map[string]any{"type": "agent_start"})
		// Each step sends one frame. A short call starts and finishes within the
		// same window, between two progress snapshots of the outer call.
		steps := []struct{ id, action string }{
			{"outer", "start"}, {"outer", "update"}, {"a", "short"},
			{"outer", "update"}, {"b", "short"}, {"outer", "update"}, {"c", "short"},
			{"outer", "update"}, {"d", "start"}, {"d", "update"}, {"d", "update"},
			{"d", "end"}, {"outer", "end"},
		}
		for i, step := range steps {
			send := func(action string) {
				s.handleRawEvent(map[string]any{
					"type": "tool_execution_" + action, "toolCallId": step.id, "toolName": "bash",
					"args": map[string]any{"command": "check"}, "partialResult": "working", "result": "done",
				})
			}
			if step.action == "short" {
				send("start")
				send("end")
			} else {
				send(step.action)
			}
			want := 1797 + i
			if s.StreamSeq() < want {
				time.Sleep(sdk.StreamFrameWindow)
				synctest.Wait()
			}
			var live []map[string]any
			for _, event := range *events {
				if event["type"] == "byspace_stream_timeline" {
					live = append(live, event)
				}
			}
			if len(live) != 1 || live[0]["seq"] != want || s.StreamSeq() != want {
				t.Fatalf("want %s at %d, head %d, live %+v", step.id, want, s.StreamSeq(), live)
			}
			*events = nil
			var updated []TimelineEntry
			for _, row := range s.Timeline() {
				if row.SeqEnd > want-1 {
					updated = append(updated, row)
				}
			}
			if len(updated) != 1 || updated[0].SeqEnd != want || updated[0].Item.CallID != step.id {
				t.Fatalf("history after %d: %+v", want-1, updated)
			}
			frame, err := json.Marshal(live[0]["item"])
			if err != nil {
				t.Fatal(err)
			}
			stored, err := json.Marshal(updated[0].Item)
			if err != nil || string(frame) != string(stored) {
				t.Fatalf("seq %d live %s, history %s (%v)", want, frame, stored, err)
			}
		}
		rows := s.Timeline()
		if len(rows) != 6 {
			t.Fatalf("got %d rows, want user and five tools", len(rows))
		}
		for i, span := range [][2]int{{1797, 1809}, {1799, 1799}, {1801, 1801}, {1803, 1803}, {1805, 1808}} {
			row := rows[1+i]
			if row.Seq != span[0] || row.SeqEnd != span[1] {
				t.Fatalf("call %s spans %d..%d, want %v", row.Item.CallID, row.Seq, row.SeqEnd, span)
			}
		}
	})
}
