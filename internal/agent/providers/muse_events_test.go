package providers

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestMuseQuestionNotificationBecomesPendingPermission(t *testing.T) {
	s := &MuseSession{id: "m", subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}, pendingQuestions: map[string]map[string]any{}}
	var emitted map[string]any
	s.OnEvent(func(e map[string]any) {
		if e["type"] == "permission_requested" {
			emitted = e
		}
	})
	s.handleNotification("userInput/requested", map[string]any{"sessionId": "m", "userInputId": "q1", "toolName": "ask", "questions": []any{map[string]any{"id": "q", "header": "Choice", "question": "Pick?", "options": []any{}, "selection": map[string]any{"mode": "single"}}}})
	if len(s.PendingPermissions()) != 1 || emitted == nil {
		t.Fatalf("pending=%v event=%v", s.PendingPermissions(), emitted)
	}
}
func TestMuseNotificationMapsTimelineAndCompletion(t *testing.T) {
	s := &MuseSession{id: "muse-1", status: "running", finish: make(chan struct{}), timeline: []sdk.TimelineEntry{}, subs: map[int]func(map[string]any){}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.handleNotification("item/updated", map[string]any{"sessionId": "muse-1", "item": map[string]any{"itemId": "msg-1", "kind": "agentMessage", "text": "hello from muse"}})
	if got := s.LastAssistantText(); got != "hello from muse" {
		t.Fatalf("assistant=%q", got)
	}
	s.handleNotification("turn/started", map[string]any{"sessionId": "muse-1", "turnId": "turn-1"})
	s.handleNotification("turn/completed", map[string]any{"sessionId": "muse-1", "turnId": "turn-1"})
	if s.Status() != "idle" || len(events) != 2 || events[1]["type"] != "agent_end" {
		t.Fatalf("status=%q events=%v", s.Status(), events)
	}
}
