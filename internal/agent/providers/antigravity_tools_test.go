package providers

import (
	"testing"
)

func TestAntigravityNativeToolDetails(t *testing.T) {
	cases := []struct {
		name, kind    string
		input, output map[string]any
		content       []any
		want          map[string]any
	}{
		{"run_command", "execute", map[string]any{"CommandLine": "printf hello"}, map[string]any{"output": "hello", "exit_code": 0}, nil, map[string]any{"type": "shell", "command": "printf hello", "output": "hello", "exitCode": 0}},
		{"read_file", "read", map[string]any{"Path": "src/main.go", "StartLine": 4, "EndLine": 7}, nil, nil, map[string]any{"type": "read", "filePath": "src/main.go", "offset": 4, "limit": 4}},
		{"read_file", "read", map[string]any{"path": "src/lowercase.go", "offset": 2, "limit": 3}, nil, nil, map[string]any{"type": "read", "filePath": "src/lowercase.go", "offset": 2, "limit": 3}},
		{"write_file", "edit", map[string]any{"Path": "src/new.go", "Content": "package main\n"}, nil, nil, map[string]any{"type": "write", "filePath": "src/new.go", "content": "package main\n"}},
		{"edit_file", "edit", map[string]any{"Path": "src/main.go", "Target": "old", "Replacement": "new"}, nil, []any{map[string]any{"type": "diff", "path": "src/actual.go", "oldText": "before", "newText": "after"}}, map[string]any{"type": "edit", "filePath": "src/main.go", "oldString": "before", "newString": "after"}},
		{"search_web", "search", map[string]any{"query": "ACP reference"}, nil, nil, map[string]any{"type": "search", "toolName": "web_search", "query": "ACP reference"}},
		{"mcp_docs_ref_agents_list", "other", map[string]any{"toolSummary": "List agents", "scope": "local"}, nil, nil, map[string]any{"type": "unknown", "input": map[string]any{"scope": "local"}, "output": nil}},
		{"invoke_subagent", "other", map[string]any{"Role": "reviewer", "TypeName": "code-review", "Model": "model-a", "Workspace": "/work", "Prompt": "Review changes"}, map[string]any{"ok": true}, nil, map[string]any{"type": "plain_text", "icon": "bot", "label": "reviewer (model-a)", "text": "Role: reviewer\nType: code-review\nModel: model-a\nWorkspace: /work\n\nReview changes\n\n{\"ok\":true}"}},
		{"send_message", "other", map[string]any{"Recipient": "worker", "Message": "Summarize findings"}, nil, nil, map[string]any{"type": "plain_text", "icon": "bot", "label": "To worker", "text": "Summarize findings"}},
		{"manage_subagents", "other", map[string]any{"Action": "wait", "ConversationIds": []any{"a", "b"}}, nil, nil, map[string]any{"type": "plain_text", "icon": "bot", "label": "wait (2)", "text": "Action: wait\nConversation IDs: a, b"}},
		{"define_subagent", "other", map[string]any{"Name": "reviewer", "Description": "Review code", "SystemPrompt": "Be concise"}, nil, nil, map[string]any{"type": "plain_text", "icon": "bot", "label": "reviewer", "text": "Review code\n\nBe concise"}},
		{"call_mcp_tool", "other", map[string]any{"ServerName": "docs", "ToolName": "find", "Arguments": map[string]any{"query": "ACP"}}, map[string]any{"result": "ok"}, nil, map[string]any{"type": "unknown", "input": map[string]any{"query": "ACP"}, "output": map[string]any{"result": "ok"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initial := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "call_native", "name": tc.name, "title": "Native tool", "kind": tc.kind, "status": "in_progress", "rawInput": tc.input}
			final := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "call_native", "status": "completed"}
			if tc.output != nil {
				final["rawOutput"] = tc.output
			}
			if tc.content != nil {
				final["content"] = tc.content
			}
			s, ctx, events, _ := startAntigravityTest(t, "antigravity", []agyStep{agyUpdate(initial), agyUpdate(final)})
			if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			awaitAntigravityEvent(t, ctx, events, "agent_end")
			rows := s.Timeline()
			if len(rows) != 2 {
				t.Fatalf("timeline: %+v", rows)
			}
			requireACPDetail(t, rows[1].Item.Detail, detailWireMap(t, tc.want))
			expectedName := tc.name
			if tc.name == "mcp_docs_ref_agents_list" {
				expectedName = "docs_ref.agents_list"
			}
			if tc.name == "call_mcp_tool" {
				expectedName = "docs.find"
			}
			if rows[1].Item.Name != expectedName || rows[1].Item.Status != "completed" {
				t.Fatalf("native tool: %+v", rows[1].Item)
			}
		})
	}
}
