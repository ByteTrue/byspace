package providers

import (
	"slices"
	"testing"
)

func TestClaudeNativePermissionCardsAndResponses(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		input      map[string]any
	}{
		{"Write", "tool", map[string]any{"file_path": "matrix.txt", "content": "fixture"}},
		{"AskUserQuestion", "question", map[string]any{"questions": []any{map[string]any{
			"header": "Shade", "question": "Choose color?", "multiSelect": false,
			"options": []any{map[string]any{"label": "Blue"}, map[string]any{"label": "Yellow"}},
		}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, _, next := claudeWithdrawalSession(t)
			s.pendingPermissions = make(map[string]map[string]any)
			s.eventSubscribers = make(map[int]func(map[string]any))
			var card map[string]any
			s.OnEvent(func(ev map[string]any) {
				if ev["type"] == "permission_requested" {
					card, _ = ev["request"].(map[string]any)
				}
			})
			s.handleRawEvent(map[string]any{"type": "control_request", "request_id": "req", "request": map[string]any{
				"subtype": "can_use_tool", "tool_name": tc.name, "tool_use_id": "toolu_1", "input": tc.input,
			}})
			pending := s.PendingPermissions()
			if len(pending) != 1 || pending[0]["kind"] != tc.kind || card["kind"] != tc.kind || card["id"] != "req" || card["name"] != tc.name || card["input"] == nil {
				t.Fatalf("card=%v pending=%v", card, pending)
			}
			reply := map[string]any{"behavior": "allow"}
			if tc.kind == "question" {
				reply["updatedInput"] = map[string]any{"answers": map[string]any{"Shade": "Blue"}}
			}
			if err := s.RespondToPermission("req", reply); err != nil {
				t.Fatal(err)
			}
			envelope := next()["response"].(map[string]any)
			input := envelope["response"].(map[string]any)["updatedInput"].(map[string]any)
			if tc.kind == "question" {
				answers, _ := input["answers"].(map[string]any)
				if answers["Choose color?"] != "Blue" || input["questions"] == nil {
					t.Fatalf("question reply = %v", input)
				}
			} else if input["file_path"] != "matrix.txt" || input["content"] != "fixture" {
				t.Fatalf("write reply = %v", input)
			}
		})
	}
}

func TestClaudeRoutesPermissionPromptsOverStdioWithoutChangingMode(t *testing.T) {
	for _, mode := range []string{"", "default", "acceptEdits", "plan"} {
		args := claudeLaunchArgs(LaunchConfig{ModeID: mode})
		if i := slices.Index(args, "--permission-prompt-tool"); i < 0 || i+1 >= len(args) || args[i+1] != "stdio" {
			t.Errorf("no interactive permission channel: %v", args)
		}
		i := slices.Index(args, "--permission-mode")
		if mode == "" && i != -1 || mode != "" && (i < 0 || i+1 >= len(args) || args[i+1] != mode) {
			t.Errorf("permission mode %q changed: %v", mode, args)
		}
	}
}
