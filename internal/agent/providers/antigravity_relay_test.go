package providers

import "testing"

func TestAntigravityRelayedToolsKeepApprovalsWithoutDuplicateTimeline(t *testing.T) {
	const child = "01234567-89ab-cdef-0123-456789abcdef:call_child"
	for _, tc := range []struct {
		name, provider string
		auto           bool
	}{
		{"agy/auto", "agy", true}, {"agy/manual", "agy", false},
		{"antigravity/auto", "antigravity", true}, {"antigravity/manual", "antigravity", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := map[string]any{"toolCallId": child, "name": "run_command", "title": "Child build", "kind": "execute", "status": "pending", "rawInput": map[string]any{"CommandLine": "build"}}
			update := map[string]any{"sessionUpdate": "tool_call"}
			for key, value := range call {
				update[key] = value
			}
			steps := []agyStep{
				agyUpdate(update),
				{Message: map[string]any{"jsonrpc": "2.0", "id": 78, "method": "session/request_permission", "params": map[string]any{"sessionId": "agy-test", "toolCall": call, "options": []any{map[string]any{"optionId": "allow-build", "kind": "allow_once", "name": "Build"}}}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow-build"}}},
				agyUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": child, "status": "completed"}),
				agyUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_parent", "name": "read_file", "kind": "read", "status": "completed", "rawInput": map[string]any{"Path": "README.md"}}),
			}
			s, ctx, events, _ := startAntigravityTest(t, tc.provider, steps, tc.auto)
			if !tc.auto {
				event := awaitAntigravityEvent(t, ctx, events, "permission_requested")
				request := event["request"].(map[string]any)
				requireACPDetail(t, request["detail"], map[string]any{"type": "shell", "command": "build"})
				if err := s.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			awaitAntigravityEvent(t, ctx, events, "agent_end")
			rows := s.Timeline()
			if len(rows) != 2 || rows[1].Item.CallID != "call_parent" {
				t.Fatalf("relayed child duplicated: %+v", rows)
			}
		})
	}
}
