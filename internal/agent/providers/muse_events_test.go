package providers

import (
	"context"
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
	request, _ := emitted["request"].(map[string]any)
	if emitted["requestId"] != "q1" || request["id"] != "q1" || request["kind"] != "question" {
		t.Fatalf("live question was not normalized: %#v", emitted)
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
	s.activeCommandID = "command-1"
	s.handleNotification("turn/started", map[string]any{"sessionId": "muse-1", "turnId": "turn-1", "commandId": "command-1"})
	s.handleNotification("turn/completed", map[string]any{"sessionId": "muse-1", "turnId": "turn-1", "commandId": "command-1"})
	if s.Status() != "idle" || len(events) != 3 || events[1]["type"] != "byspace_turn_started" || events[1]["turnId"] != "turn-1" || events[1]["turnToken"] != "command-1" || events[2]["type"] != "agent_end" || events[2]["turnToken"] != "command-1" {
		t.Fatalf("status=%q events=%v", s.Status(), events)
	}
}

func TestMuseStaleTerminalDoesNotFinishNewTurn(t *testing.T) {
	s := &MuseSession{id: "m", status: "running", activeTurnID: "turn-new", activeCommandID: "command-new", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	s.handleNotification("turn/completed", map[string]any{"sessionId": "m", "turnId": "turn-old"})
	if s.Status() != "running" || s.activeTurnID != "turn-new" {
		t.Fatalf("stale terminal settled active turn: status=%s turn=%s", s.Status(), s.activeTurnID)
	}
}

func TestMuseFailedTurnReturnsFailureAndEmitsFailure(t *testing.T) {
	s := &MuseSession{id: "m", status: "running", activeTurnID: "turn-1", activeCommandID: "command-1", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.handleNotification("turn/failed", map[string]any{"sessionId": "m", "turnId": "turn-1", "error": "provider rejected request"})
	if s.Status() != "idle" || s.activeTurnID != "" || s.WaitForFinish(context.Background()) == nil {
		t.Fatalf("failed turn did not settle as failed: status=%s error=%q", s.Status(), s.LastError())
	}
	if len(events) != 1 || events[0]["type"] != "byspace_turn_failed" || events[0]["turnId"] != "turn-1" || events[0]["turnToken"] != "command-1" {
		t.Fatalf("events=%v", events)
	}
}

func TestMuseTurnStartedNotificationEmitsAfterStartResponseIdentity(t *testing.T) {
	s := &MuseSession{id: "m", status: "running", activeTurnID: "turn-1", activeCommandID: "command-1", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.handleNotification("turn/started", map[string]any{"sessionId": "m", "turnId": "turn-1", "commandId": "command-1"})
	s.handleNotification("turn/started", map[string]any{"sessionId": "m", "turnId": "turn-1", "commandId": "command-1"})
	if len(events) != 1 || events[0]["type"] != "byspace_turn_started" || events[0]["turnToken"] != "command-1" {
		t.Fatalf("events=%v", events)
	}
}

func TestMuseApprovalNotificationUsesNormalizedRequestAndSuppressesSettledDuplicates(t *testing.T) {
	s := &MuseSession{id: "m", subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}, pendingQuestions: map[string]map[string]any{}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	params := map[string]any{"sessionId": "m", "approvalId": "a", "toolName": "shell", "toolInput": map[string]any{"command": "pwd"}, "currentRequirementId": "stage-a", "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved", "scope": "once"}}}
	s.handleNotification("approval/requested", params)
	if len(events) != 1 || events[0]["requestId"] != "a" || events[0]["request"].(map[string]any)["kind"] != "tool" {
		t.Fatalf("events=%#v", events)
	}
	s.handleNotification("approval/resolved", map[string]any{"approvalId": "a"})
	s.handleNotification("approval/resolved", map[string]any{"approvalId": "a"})
	resolved := 0
	for _, event := range events {
		if event["type"] == "permission_resolved" {
			resolved++
			resolution, ok := event["resolution"].(map[string]any)
			if !ok || resolution["behavior"] != "deny" || resolution["message"] != "Request closed by Muse." {
				t.Fatalf("native closure must have a wire-valid resolution: %#v", event)
			}
		}
	}
	if resolved != 1 {
		t.Fatalf("resolved event count = %d, events=%#v", resolved, events)
	}
}

func TestMuseResolvedApprovalStageIsSuppressed(t *testing.T) {
	s := &MuseSession{id: "m", subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}, pendingQuestions: map[string]map[string]any{}}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.handleNotification("approval/updated", map[string]any{"approvalId": "resolved-stage", "status": "resolved", "currentRequirementId": "stage-done", "availableChoices": []any{}})
	if len(events) != 0 || len(s.PendingPermissions()) != 0 {
		t.Fatalf("resolved stage became actionable: events=%#v pending=%#v", events, s.PendingPermissions())
	}
}
