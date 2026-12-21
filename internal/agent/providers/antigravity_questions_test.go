package providers

import "testing"

func TestAntigravityQuestionInAutoAccept(t *testing.T) {
	for _, tc := range []struct {
		name           string
		response, want map[string]any
	}{
		{"choice", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"q1": "Blue"}}}, map[string]any{"action": "accept", "content": map[string]any{"q1": "2"}}},
		{"other", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"q1": "Green"}}}, map[string]any{"action": "accept", "content": map[string]any{"q1_other": "Green"}}},
		{"dismiss", map[string]any{"behavior": "deny", "message": "Dismissed by user"}, map[string]any{"action": "cancel"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []agyStep{
				agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "ask-1", "name": "ask_question", "title": "Run ask_question", "kind": "other", "status": "in_progress"}),
				{Message: map[string]any{"jsonrpc": "2.0", "id": "elicit-1", "method": "elicitation/create", "params": map[string]any{"sessionId": "agy-test", "toolCallId": "ask-1", "mode": "form", "message": "The agent has a question.", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
					"q1":       map[string]any{"type": "string", "title": "Pick a color:", "oneOf": []any{map[string]any{"const": "1", "title": "Red"}, map[string]any{"const": "2", "title": "Blue"}}},
					"q1_other": map[string]any{"type": "string", "title": "Other", "description": "Optional free-form answer to: Pick a color:"},
				}}}}, WantResult: tc.want},
				agyUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "ask-1", "status": "completed"}),
			}
			s, ctx, events, _ := startAntigravityTest(t, "agy", steps)
			event := awaitAntigravityEvent(t, ctx, events, "permission_requested")
			request := event["request"].(map[string]any)
			if request["name"] != "ask_question" || request["kind"] != "question" {
				t.Fatalf("question: %v", request)
			}
			input := detailWireMap(t, request["input"])
			questions := input["questions"].([]any)
			if len(questions) != 1 {
				t.Fatalf("questions: %v", questions)
			}
			requireACPDetail(t, questions[0], map[string]any{"id": "q1", "header": "Pick a color:", "question": "Pick a color:", "options": []any{map[string]any{"label": "Red", "description": ""}, map[string]any{"label": "Blue", "description": ""}}, "multiSelect": false, "allowOther": true, "allowEmpty": false, "placeholder": "Optional free-form answer to: Pick a color:"})
			if err := s.RespondToPermission(request["id"].(string), tc.response); err != nil {
				t.Fatal(err)
			}
			if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			if len(s.PendingPermissions()) != 0 {
				t.Fatal("question remained pending")
			}
		})
	}
}
