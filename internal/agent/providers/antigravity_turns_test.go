package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAntigravityDeferredCancelSuppressesLateToolsAndQuestions(t *testing.T) {
	const child = "01234567-89ab-cdef-0123-456789abcdef:call_child"
	question := func(id string) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "method": "elicitation/create", "params": map[string]any{"sessionId": "agy-test", "toolCallId": child, "mode": "form", "message": "Continue?", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "boolean"}}}}}
	}
	steps := []agyStep{
		agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_work", "name": "run_command", "status": "in_progress", "rawInput": map[string]any{"CommandLine": "build"}}),
		{Result: map[string]any{"stopReason": "end_turn"}},
		{Message: question("question-1"), WantResult: map[string]any{"action": "cancel"}, CancelBefore: true},
		agyUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_work", "status": "completed"}),
		{Message: question("question-late"), WantResult: map[string]any{"action": "cancel"}},
		{Message: map[string]any{"jsonrpc": "2.0", "id": "permission-late", "method": "session/request_permission", "params": map[string]any{"sessionId": "agy-test", "toolCall": map[string]any{"toolCallId": "call_work", "name": "run_command", "status": "pending"}, "options": []any{map[string]any{"optionId": "approve", "kind": "allow_once"}}}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}},
		agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 3, "size": 1000}),
	}
	s, ctx, events, _ := startAntigravityTest(t, "agy", steps)
	awaitAntigravityEvent(t, ctx, events, "permission_requested")
	if err := s.Abort(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("cancel: %v", err)
	}
	awaitAntigravityEvent(t, ctx, events, "byspace_turn_canceled")
	awaitAntigravityEvent(t, ctx, events, "usage_updated")
	if len(s.PendingPermissions()) != 0 {
		t.Fatal("late question resurfaced")
	}
	rows := s.Timeline()
	if len(rows) != 2 || rows[1].Item.Status != "canceled" {
		t.Fatalf("late tool resurrected: %+v", rows)
	}
	if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("late update changed outcome: %v", err)
	}
}

func TestAntigravityCancelSuppressesTextUntilNativeTerminal(t *testing.T) {
	question := map[string]any{"jsonrpc": "2.0", "id": "question", "method": "elicitation/create", "params": map[string]any{
		"sessionId": "agy-test", "toolCallId": "ask", "mode": "form", "message": "Continue?",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "boolean"}}},
	}}
	steps := []agyStep{
		agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "ask", "name": "ask_question", "status": "in_progress"}),
		{Message: question, WantResult: map[string]any{"action": "cancel"}, CancelBefore: true},
		agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Canceled reply residue"}}),
		agyUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Canceled thought residue"}}),
		{Result: map[string]any{"stopReason": "cancelled"}},
		{Gate: "after-terminal"},
		agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "New native activity"}}),
		agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 1000}),
	}
	s, ctx, events, release := startAntigravityTest(t, "agy", steps)
	awaitAntigravityEvent(t, ctx, events, "permission_requested")
	if err := s.Abort(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("cancel: %v", err)
	}
	for _, row := range s.Timeline() {
		if row.Item.Type == "tool_call" && (row.Item.Status != "canceled" || row.Item.Error != nil) {
			t.Fatalf("canceled tool must retain the wire schema's null error: %#v", row)
		}
		if row.Item.Type == "assistant_message" || row.Item.Type == "reasoning" {
			t.Fatalf("canceled content reached the timeline: %#v", row)
		}
	}
	release("after-terminal")
	awaitAntigravityEvent(t, ctx, events, "usage_updated")
	rows := s.Timeline()
	if rows[len(rows)-1].Item.Text != "New native activity" {
		t.Fatalf("native terminal did not reopen updates: %#v", rows)
	}
}

func TestAntigravityWaitsForReplyAfterForegroundCompletion(t *testing.T) {
	steps := []agyStep{
		agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_work", "name": "run_command", "status": "in_progress", "rawInput": map[string]any{"CommandLine": "build"}}),
		{Result: map[string]any{"stopReason": "end_turn"}},
		agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Still building."}}),
		agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 1000}),
		{Gate: "complete"},
		agyUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_work", "status": "completed"}),
		agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 2, "size": 1000}),
		{Gate: "reply"},
		agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "\n⚠ agent executor error: result processing failed\n"}}),
		agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 3, "size": 1000}),
	}
	s, ctx, events, release := startAntigravityTest(t, "agy", steps)
	awaitAntigravityEvent(t, ctx, events, "usage_updated")
	release("complete")
	awaitAntigravityEvent(t, ctx, events, "usage_updated")
	wait, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	err := s.WaitForFinish(wait)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("settled on stale progress reply: %v", err)
	}
	release("reply")
	if err := s.WaitForFinish(ctx); err == nil || err.Error() != "agent executor error: result processing failed" {
		t.Fatalf("late executor failure: %v", err)
	}
	awaitAntigravityEvent(t, ctx, events, "byspace_turn_failed")
}

func TestAntigravityForegroundTurnSettlement(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		input      map[string]any
		foreground bool
	}{
		{"foreground", "run_command", map[string]any{"CommandLine": "build"}, true},
		{"daemon", "run_command", map[string]any{"CommandLine": "serve", "IsDaemon": true}, false},
		{"string-is-not-daemon", "run_command", map[string]any{"CommandLine": "build", "IsDaemon": "true"}, true},
		{"recurring", "schedule", map[string]any{"CronExpression": "*/15 * * * *"}, false},
		{"one-shot", "schedule", map[string]any{"CronExpression": " "}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []agyStep{
				agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_work", "name": tc.tool, "status": "in_progress", "rawInput": tc.input}),
				{Result: map[string]any{"stopReason": "end_turn"}},
				agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 1000}),
				{Gate: "finish"},
				agyUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_work", "status": "completed"}),
				agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Work finished."}}),
				agyUpdate(map[string]any{"sessionUpdate": "usage_update", "used": 2, "size": 1000}),
			}
			s, ctx, events, release := startAntigravityTest(t, "agy", steps)
			awaitAntigravityEvent(t, ctx, events, "usage_updated")
			if tc.foreground {
				wait, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
				err := s.WaitForFinish(wait)
				cancel()
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("foreground settled before completion: %v", err)
				}
				if err := s.Prompt(ctx, "too early", nil); err == nil {
					t.Fatal("accepted overlapping foreground turn")
				}
			} else if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			release("finish")
			awaitAntigravityEvent(t, ctx, events, "usage_updated")
			if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			if tc.foreground {
				awaitAntigravityEvent(t, ctx, events, "agent_end")
				rows := s.Timeline()
				if len(rows) != 3 || rows[1].Item.Status != "completed" || rows[2].Item.Text != "Work finished." || rows[2].TurnID != rows[1].TurnID {
					t.Fatalf("settled timeline: %+v", rows)
				}
			}
		})
	}
}
