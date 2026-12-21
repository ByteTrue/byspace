package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The subprocess speaks native ACP over stdio; it never starts a provider or daemon.
// The wire fixtures follow pinned a657c855 acp-agent.ts tool/content and permission contracts.
type acpDetailStep struct {
	Message    map[string]any `json:"message"`
	WantResult map[string]any `json:"wantResult,omitempty"`
}

func detailUpdate(update map[string]any) acpDetailStep {
	return acpDetailStep{Message: map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "details", "update": update}}}
}

func TestACPDetailsPeer(t *testing.T) {
	path := os.Getenv("BYSPACE_ACP_DETAIL_SCRIPT")
	if path == "" {
		return
	}
	if err := runACPDetailsPeer(path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runACPDetailsPeer(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var steps []acpDetailStep
	if err := json.Unmarshal(data, &steps); err != nil {
		return err
	}
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var msg map[string]any
		if err := dec.Decode(&msg); err != nil {
			return err
		}
		result := map[string]any{}
		switch msg["method"] {
		case "initialize":
			result["protocolVersion"] = 1
		case "session/new":
			result["sessionId"] = "details"
		case "session/prompt":
			for _, step := range steps {
				if err := enc.Encode(step.Message); err != nil {
					return err
				}
				if step.WantResult != nil {
					var reply map[string]any
					if err := dec.Decode(&reply); err != nil {
						return err
					}
					if reply["id"] != step.Message["id"] || !reflect.DeepEqual(reply["result"], step.WantResult) {
						return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32000, "message": fmt.Sprintf("unexpected native reply: %v", reply)}})
					}
				}
			}
			result["stopReason"] = "end_turn"
		default:
			return fmt.Errorf("unexpected ACP method: %v", msg["method"])
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result}); err != nil {
			return err
		}
	}
}

func startACPDetails(t *testing.T, steps []acpDetailStep) (*ACPSession, context.Context, <-chan map[string]any) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "script.json")
	data, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	s, err := StartACPSession(LaunchConfig{Provider: "details", Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_ACP_DETAIL_SCRIPT="+path)}, ProviderSpec{ID: "details", Binary: exe, DefaultArgs: []string{"-test.run=^TestACPDetailsPeer$"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.CloseAndWait(); err != nil {
			t.Error(err)
		}
	})
	events := make(chan map[string]any, 128)
	s.OnEvent(func(event map[string]any) { events <- event })
	if err := s.Prompt(ctx, "Review the tool details", nil); err != nil {
		t.Fatal(err)
	}
	return s, ctx, events
}

func awaitACPDetailEvent(t *testing.T, ctx context.Context, events <-chan map[string]any, kind string) map[string]any {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event["type"] == "byspace_turn_failed" {
				t.Fatalf("native fixture failed: %v", event)
			}
			if event["type"] == kind {
				return event
			}
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", kind, ctx.Err())
		}
	}
}

// Round-trip the public contract, not private metadata or the adapter's caches.
func detailWireMap(t *testing.T, value any) map[string]any {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func requireACPDetail(t *testing.T, value any, want map[string]any) {
	t.Helper()
	got := detailWireMap(t, value)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("visible detail = %#v, want %#v", got, want)
	}
}

func TestACPDetailsMergedEditApprovalAndContentOnlyTimeline(t *testing.T) {
	diff := func(old, next string) []any {
		return []any{map[string]any{"type": "diff", "path": "src/main.go", "oldText": old, "newText": next}}
	}
	steps := []acpDetailStep{
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "edit-1", "title": "Update the greeting", "kind": "edit", "status": "pending", "locations": []any{map[string]any{"path": "src/main.go", "line": 12}}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "edit-1", "content": diff("hello", "hi")}),
		{Message: map[string]any{"jsonrpc": "2.0", "id": 77, "method": "session/request_permission", "params": map[string]any{
			"sessionId": "details", "toolCall": map[string]any{"toolCallId": "edit-1", "status": "pending"},
			"options": []any{map[string]any{"optionId": "approve-edit", "name": "Apply change", "kind": "allow_once"}, map[string]any{"optionId": "reject-edit", "name": "Keep original", "kind": "reject_once"}},
		}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "approve-edit"}}},
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "edit-1", "content": diff("hello", "welcome")}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "edit-1", "status": "completed"}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "edit-1", "status": "completed"}),
	}
	s, ctx, events := startACPDetails(t, steps)
	event := awaitACPDetailEvent(t, ctx, events, "permission_requested")
	request := detailWireMap(t, event["request"])
	if request["title"] != "Update the greeting" || request["name"] != "edit" {
		t.Fatalf("approval identity = %v", request)
	}
	requireACPDetail(t, request["detail"], map[string]any{"type": "edit", "filePath": "src/main.go", "oldString": "hello", "newString": "hi"})
	actions := request["actions"].([]any)
	if len(actions) != 2 || actions[0].(map[string]any)["id"] != "approve-edit" || actions[1].(map[string]any)["id"] != "reject-edit" {
		t.Fatalf("actions = %v", actions)
	}
	if err := s.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow", "selectedActionId": "approve-edit"}); err != nil {
		t.Fatal(err)
	}
	var last map[string]any
	ends := 0
	for {
		event = awaitACPDetailEventAny(t, ctx, events)
		if event["type"] == "tool_execution_end" {
			ends++
		}
		if event["type"] == "byspace_stream_timeline" {
			item := detailWireMap(t, event["item"])
			if item["type"] == "tool_call" {
				last = item
			}
		}
		if event["type"] == "agent_end" {
			break
		}
	}
	if err := s.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	if ends != 1 || last["name"] != "Update the greeting" || last["status"] != "completed" {
		t.Fatalf("terminal events=%d item=%v", ends, last)
	}
	want := map[string]any{"type": "edit", "filePath": "src/main.go", "oldString": "hello", "newString": "welcome"}
	requireACPDetail(t, last["detail"], want)
	for _, entry := range s.Timeline() {
		if entry.Item.Type == "tool_call" {
			requireACPDetail(t, entry.Item.Detail, want)
		}
	}
}

func TestACPDetailsDiffPathReachesApprovalAndTimeline(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		input     map[string]any
		locations []any
		wantPath  string
	}{
		{name: "diff-only", kind: "edit", wantPath: "src/diff.go"},
		{name: "delete-diff-only", kind: "delete", wantPath: "src/diff.go"},
		{name: "input-before-diff", kind: "edit", input: map[string]any{"filePath": "src/input.go"}, wantPath: "src/input.go"},
		{name: "location-before-input-and-diff", kind: "edit", input: map[string]any{"path": "src/input.go"}, locations: []any{map[string]any{"path": "src/location.go"}}, wantPath: "src/location.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			initial := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "diff-path", "title": "Update the greeting", "kind": tc.kind, "status": "pending"}
			if tc.input != nil {
				initial["rawInput"] = tc.input
			}
			if tc.locations != nil {
				initial["locations"] = tc.locations
			}
			s, ctx, events := startACPDetails(t, []acpDetailStep{
				detailUpdate(initial),
				detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "diff-path", "content": []any{map[string]any{"type": "diff", "path": "src/diff.go", "oldText": "hello", "newText": "hi"}}}),
				{Message: map[string]any{"jsonrpc": "2.0", "id": 80, "method": "session/request_permission", "params": map[string]any{
					"toolCall": map[string]any{"toolCallId": "diff-path"},
					"options":  []any{map[string]any{"optionId": "apply", "name": "Apply change", "kind": "allow_once"}},
				}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "apply"}}},
				detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "diff-path", "status": "completed"}),
			})
			want := map[string]any{"type": "edit", "filePath": tc.wantPath, "oldString": "hello", "newString": "hi"}
			if tc.kind == "delete" {
				want["newString"] = ""
			}
			request := detailWireMap(t, awaitACPDetailEvent(t, ctx, events, "permission_requested")["request"])
			t.Run("approval", func(t *testing.T) {
				requireACPDetail(t, request["detail"], want)
			})
			if err := s.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow", "selectedActionId": "apply"}); err != nil {
				t.Fatal(err)
			}
			var last map[string]any
			for {
				event := awaitACPDetailEventAny(t, ctx, events)
				if event["type"] == "byspace_stream_timeline" {
					item := detailWireMap(t, event["item"])
					if item["type"] == "tool_call" {
						last = item
					}
				}
				if event["type"] == "agent_end" {
					break
				}
			}
			if err := s.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			t.Run("stream-timeline", func(t *testing.T) {
				requireACPDetail(t, last["detail"], want)
			})
			t.Run("retained-timeline", func(t *testing.T) {
				for _, entry := range s.Timeline() {
					if entry.Item.Type == "tool_call" {
						requireACPDetail(t, entry.Item.Detail, want)
						return
					}
				}
				t.Fatal("no tool timeline item")
			})
		})
	}
}

func TestACPDetailsResourcesReachApprovalAndMessagesWithoutBinaryData(t *testing.T) {
	content := []any{
		map[string]any{"type": "content", "content": map[string]any{"type": "resource_link", "uri": "file:///docs/guide.md", "title": "Guide"}},
		map[string]any{"type": "content", "content": map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///docs/note.txt", "text": "Embedded note"}}},
		map[string]any{"type": "content", "content": map[string]any{"type": "resource", "resource": map[string]any{"mimeType": "application/pdf", "blob": "PRIVATE_PDF_BYTES"}}},
		map[string]any{"type": "content", "content": map[string]any{"type": "image", "mimeType": "image/png", "data": "PRIVATE_IMAGE_BYTES"}},
		map[string]any{"type": "content", "content": map[string]any{"type": "audio", "mimeType": "audio/wav", "data": "PRIVATE_AUDIO_BYTES"}},
	}
	wantText := "Guide (file:///docs/guide.md)\nEmbedded note\n[resource:application/pdf]\n[image]\n[audio]"
	steps := []acpDetailStep{
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "read-1", "title": "Review attached guide", "kind": "read", "rawInput": map[string]any{"offset": 3, "limit": 20}, "locations": []any{map[string]any{"path": "docs/guide.md"}}}),
		{Message: map[string]any{"jsonrpc": "2.0", "id": 78, "method": "session/request_permission", "params": map[string]any{
			"toolCall": map[string]any{"toolCallId": "read-1", "content": content},
			"options":  []any{map[string]any{"optionId": "read", "name": "Read", "kind": "allow_once"}},
		}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "read"}}},
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "read-1", "status": "completed"}),
	}
	for _, block := range content {
		steps = append(steps, detailUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": block.(map[string]any)["content"]}))
	}
	s, ctx, events := startACPDetails(t, steps)
	request := detailWireMap(t, awaitACPDetailEvent(t, ctx, events, "permission_requested")["request"])
	want := map[string]any{"type": "read", "filePath": "docs/guide.md", "content": wantText, "offset": float64(3), "limit": float64(20)}
	requireACPDetail(t, request["detail"], want)
	assertNoACPBinaryData(t, request)
	if err := s.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow", "selectedActionId": "read"}); err != nil {
		t.Fatal(err)
	}
	awaitACPDetailEvent(t, ctx, events, "agent_end")
	var assistant string
	for _, entry := range s.Timeline() {
		assertNoACPBinaryData(t, entry)
		if entry.Item.Type == "tool_call" {
			requireACPDetail(t, entry.Item.Detail, want)
		}
		if entry.Item.Type == "assistant_message" {
			assistant += entry.Item.Text
		}
	}
	if assistant != strings.ReplaceAll(wantText, "\n", "") {
		t.Fatalf("assistant resources = %q", assistant)
	}
}

func TestACPDetailsExecuteUsesNativeCommandAndContentOutput(t *testing.T) {
	steps := []acpDetailStep{
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "exec-1", "title": "Check the workspace", "kind": "execute", "rawInput": map[string]any{"command": "git", "args": []any{"status", "--short"}, "cwd": "/workspace"}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "exec-1", "rawOutput": map[string]any{"output": "old output", "exitCode": 0}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "exec-1", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": " M main.go"}}}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "exec-1", "status": "completed"}),
	}
	s, ctx, events := startACPDetails(t, steps)
	awaitACPDetailEvent(t, ctx, events, "agent_end")
	for _, entry := range s.Timeline() {
		if entry.Item.Type == "tool_call" {
			requireACPDetail(t, entry.Item.Detail, map[string]any{"type": "shell", "command": "git status --short", "cwd": "/workspace", "output": " M main.go", "exitCode": float64(0)})
			return
		}
	}
	t.Fatal("no tool timeline item")
}

func TestACPDetailsTerminalCommand(t *testing.T) {
	if os.Getenv("BYSPACE_ACP_TERMINAL_DETAIL") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "native terminal output")
	os.Exit(0)
}

func TestACPDetailsTerminalReferenceReachesApprovalAndTimeline(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	steps := []acpDetailStep{
		{Message: map[string]any{"jsonrpc": "2.0", "id": 401, "method": "terminal/create", "params": map[string]any{"command": exe, "args": []any{"-test.run=^TestACPDetailsTerminalCommand$"}, "env": []any{map[string]any{"name": "BYSPACE_ACP_TERMINAL_DETAIL", "value": "1"}}, "cwd": cwd}}, WantResult: map[string]any{"terminalId": "acp_term_401"}},
		{Message: map[string]any{"jsonrpc": "2.0", "id": 402, "method": "terminal/wait_for_exit", "params": map[string]any{"terminalId": "acp_term_401"}}, WantResult: map[string]any{"exitCode": 0}},
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "terminal-1", "title": "Run focused checks", "kind": "execute"}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "terminal-1", "content": []any{map[string]any{"type": "terminal", "terminalId": "acp_term_401"}}}),
		{Message: map[string]any{"jsonrpc": "2.0", "id": 79, "method": "session/request_permission", "params": map[string]any{"toolCall": map[string]any{"toolCallId": "terminal-1"}, "options": []any{map[string]any{"optionId": "continue", "kind": "allow_once", "name": "Continue"}}}}, WantResult: map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "continue"}}},
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "terminal-1", "status": "completed"}),
		{Message: map[string]any{"jsonrpc": "2.0", "id": 403, "method": "terminal/release", "params": map[string]any{"terminalId": "acp_term_401"}}, WantResult: map[string]any{}},
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "terminal-1", "status": "completed"}),
	}
	s, ctx, events := startACPDetails(t, steps)
	request := detailWireMap(t, awaitACPDetailEvent(t, ctx, events, "permission_requested")["request"])
	want := map[string]any{"type": "shell", "command": exe + " -test.run=^TestACPDetailsTerminalCommand$", "cwd": cwd, "output": "native terminal output", "exitCode": float64(0)}
	requireACPDetail(t, request["detail"], want)
	if err := s.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow", "selectedActionId": "continue"}); err != nil {
		t.Fatal(err)
	}
	awaitACPDetailEvent(t, ctx, events, "agent_end")
	for _, entry := range s.Timeline() {
		if entry.Item.Type == "tool_call" {
			requireACPDetail(t, entry.Item.Detail, want)
			return
		}
	}
	t.Fatal("no terminal timeline item")
}

func TestACPDetailsSearchUsesLocationsAndResourceLinks(t *testing.T) {
	steps := []acpDetailStep{
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "search-1", "title": "Find relevant documentation", "kind": "search", "rawInput": map[string]any{"query": "ACP tool content"}, "locations": []any{map[string]any{"path": "docs/providers.md"}}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "search-1", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "resource_link", "title": "ACP documentation", "uri": "https://agentclientprotocol.com/"}}}, "status": "completed"}),
	}
	s, ctx, events := startACPDetails(t, steps)
	awaitACPDetailEvent(t, ctx, events, "agent_end")
	for _, entry := range s.Timeline() {
		if entry.Item.Type == "tool_call" {
			requireACPDetail(t, entry.Item.Detail, map[string]any{"type": "search", "toolName": "web_search", "query": "ACP tool content", "content": "ACP documentation (https://agentclientprotocol.com/)", "filePaths": []any{"docs/providers.md"}, "webResults": []any{map[string]any{"title": "ACP documentation", "url": "https://agentclientprotocol.com/"}}})
			return
		}
	}
	t.Fatal("no search timeline item")
}

func TestACPDetailsKindSpecificFieldsSurviveDisplayTitles(t *testing.T) {
	cases := []struct {
		name   string
		update map[string]any
		want   map[string]any
	}{
		{"edit-input", map[string]any{"kind": "edit", "rawInput": map[string]any{"filePath": "a.go", "oldString": "before", "newString": "after"}}, map[string]any{"type": "edit", "filePath": "a.go", "oldString": "before", "newString": "after"}},
		{"delete", map[string]any{"kind": "delete", "rawInput": map[string]any{"path": "old.go", "oldText": "obsolete"}}, map[string]any{"type": "edit", "filePath": "old.go", "oldString": "obsolete", "newString": ""}},
		{"fetch", map[string]any{"kind": "fetch", "rawInput": map[string]any{"url": "https://example.com/docs", "prompt": "Find usage"}, "rawOutput": map[string]any{"text": "Documentation", "status": 200}}, map[string]any{"type": "fetch", "url": "https://example.com/docs", "prompt": "Find usage", "result": "Documentation", "code": float64(200)}},
		{"think", map[string]any{"kind": "think", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Inspect the boundary"}}}}, map[string]any{"type": "plain_text", "label": "Human-readable work", "icon": "brain", "text": "Inspect the boundary"}},
		{"mode", map[string]any{"kind": "switch_mode", "rawInput": "Review mode"}, map[string]any{"type": "plain_text", "label": "Human-readable work", "icon": "sparkles", "text": "Review mode"}},
		{"other", map[string]any{"kind": "other", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Tool result"}}}}, map[string]any{"type": "plain_text", "label": "Human-readable work", "icon": "wrench", "text": "Tool result"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.update["sessionUpdate"] = "tool_call"
			tc.update["toolCallId"] = "kind-1"
			tc.update["title"] = "Human-readable work"
			tc.update["status"] = "completed"
			s, ctx, events := startACPDetails(t, []acpDetailStep{detailUpdate(tc.update)})
			awaitACPDetailEvent(t, ctx, events, "agent_end")
			for _, entry := range s.Timeline() {
				if entry.Item.Type == "tool_call" {
					requireACPDetail(t, entry.Item.Detail, tc.want)
					return
				}
			}
			t.Fatal("no tool timeline item")
		})
	}
}

func TestACPDetailsContentOnlyFailureHasVisibleError(t *testing.T) {
	s, ctx, events := startACPDetails(t, []acpDetailStep{
		detailUpdate(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "failed-1", "title": "Check the build", "kind": "execute", "rawInput": map[string]any{"command": "go test ./internal/agent/providers"}}),
		detailUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "failed-1", "status": "failed", "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "Build failed: missing dependency"}}}}),
	})
	awaitACPDetailEvent(t, ctx, events, "agent_end")
	for _, entry := range s.Timeline() {
		if entry.Item.Type != "tool_call" {
			continue
		}
		wire := detailWireMap(t, entry.Item)
		if wire["status"] != "failed" {
			t.Fatalf("failed status = %v", wire)
		}
		requireACPDetail(t, wire["error"], map[string]any{"message": "Build failed: missing dependency"})
		requireACPDetail(t, wire["detail"], map[string]any{"type": "shell", "command": "go test ./internal/agent/providers", "output": "Build failed: missing dependency"})
		return
	}
	t.Fatal("no failed tool timeline item")
}

func assertNoACPBinaryData(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "PRIVATE_") {
		t.Fatalf("binary attachment leaked on wire: %s", data)
	}
}

func awaitACPDetailEventAny(t *testing.T, ctx context.Context, events <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case event := <-events:
		if event["type"] == "byspace_turn_failed" {
			t.Fatalf("native fixture failed: %v", event)
		}
		return event
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}
