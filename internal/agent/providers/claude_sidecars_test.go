package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestClaudeSidecarsRecoverHistoryAndNestedOwnership(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "root.jsonl")
	sidecars := filepath.Join(dir, "root", "subagents")
	if err := os.MkdirAll(sidecars, 0o755); err != nil {
		t.Fatal(err)
	}
	rootLine := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"root-tool","name":"Agent","input":{"description":"Root child"}}]}}`
	childLines := `{"type":"user","message":{"content":[{"type":"text","text":"Do the child work"}]}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"CLAUDE_CHILD_SENTINEL"},{"type":"tool_use","id":"bash-tool","name":"Bash","input":{"command":"printf sentinel"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"bash-tool","content":"NESTED_BACKGROUND_SENTINEL"}]}}` + "\n" +
		`{"type":"attachment","attachment":{"prompt":"<task-notification>\\n<task-id>background-1</task-id>\\n<status>completed</status>\\n<summary>Background command completed (exit code 0)</summary>\\n</task-notification>"}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"grand-tool","name":"Agent","input":{"description":"Grandchild"}}]}}`
	grandLine := `{"type":"assistant","message":{"content":[{"type":"text","text":"GRANDCHILD_DONE"}]}}`
	for path, body := range map[string]string{
		root: rootLine,
		filepath.Join(sidecars, "agent-root.jsonl"):  childLines,
		filepath.Join(sidecars, "agent-grand.jsonl"): grandLine,
	} {
		if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"agent-root.meta.json":  `{"toolUseId":"root-tool","description":"Root child","agentType":"Explore","spawnDepth":1}`,
		"agent-grand.meta.json": `{"toolUseId":"grand-tool","description":"Grandchild","agentType":"Explore","spawnDepth":2}`,
	} {
		if err := os.WriteFile(filepath.Join(sidecars, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &ClaudeSession{sessionFile: root, subagents: make(map[string]sdk.SubagentDescriptor), subagentTimelines: make(map[string][]sdk.TimelineEntry)}
	subagents := s.ListSubagents("parent-agent")
	if len(subagents) != 2 {
		t.Fatalf("subagents = %#v", subagents)
	}
	byID := make(map[string]sdk.SubagentDescriptor)
	for _, subagent := range subagents {
		byID[subagent.ID] = subagent
	}
	if byID["root-tool"].ParentSubagentID != nil {
		t.Fatalf("root parent = %#v", byID["root-tool"].ParentSubagentID)
	}
	if got := byID["grand-tool"].ParentSubagentID; got == nil || *got != "root-tool" {
		t.Fatalf("grandchild parent = %#v", got)
	}
	timeline, err := s.SubagentTimeline("parent-agent", "root-tool")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range timeline {
		if entry.Item.Type == "assistant_message" && entry.Item.Text == "CLAUDE_CHILD_SENTINEL" {
			found = true
		}
	}
	if !found {
		t.Fatalf("timeline = %#v", timeline)
	}
	encoded, err := json.Marshal(timeline)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), "NESTED_BACKGROUND_SENTINEL") || !strings.Contains(string(encoded), "task_notification") {
		t.Fatalf("sidecar tool output or notification missing: %s", encoded)
	}
}

func TestClaudeSidecarsRequireProvenOwnershipBeforePublishing(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "root.jsonl")
	sidecars := filepath.Join(dir, "root", "subagents")
	if err := os.MkdirAll(sidecars, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	declare := func(id string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Agent","input":{}}]}}`
	}
	write(root, declare("direct"))
	// Descendants precede parents in directory order. Neither depth nor another
	// unowned sidecar's declaration proves membership in this session's tree.
	for name, fixture := range map[string]struct{ id, body string }{
		"a-grandchild":  {"grandchild", declare("great-grandchild")},
		"b-great":       {"great-grandchild", `{"type":"assistant","message":{"content":[{"type":"text","text":"owned output"}]}}`},
		"z-direct":      {"direct", declare("grandchild")},
		"ambient":       {"ambient", declare("ambient-child")},
		"ambient-child": {"ambient-child", `{"type":"assistant","message":{"content":[{"type":"text","text":"unrelated output"}]}}`},
		"cycle-a":       {"cycle-a", declare("cycle-b")},
		"cycle-b":       {"cycle-b", declare("cycle-a")},
		"late":          {"late", `{"type":"assistant","message":{"content":[]}}`},
	} {
		write(filepath.Join(sidecars, "agent-"+name+".jsonl"), fixture.body)
		write(filepath.Join(sidecars, "agent-"+name+".meta.json"), `{"toolUseId":"`+fixture.id+`","spawnDepth":1}`)
	}
	s := &ClaudeSession{sessionFile: root, subagents: make(map[string]sdk.SubagentDescriptor)}
	children := s.ListSubagents("parent")
	if len(children) != 3 {
		t.Fatalf("published %d children, want only the three proven descendants: %#v", len(children), children)
	}
	for id, parent := range map[string]string{"direct": "", "grandchild": "direct", "great-grandchild": "grandchild"} {
		child, ok := s.GetSubagent("parent", id)
		if !ok || child.ParentAgentID != "parent" {
			t.Fatalf("missing owned child %q: %#v", id, child)
		}
		if parent == "" {
			if child.ParentSubagentID != nil {
				t.Fatalf("direct child has a parent: %#v", child)
			}
		} else if child.ParentSubagentID == nil || *child.ParentSubagentID != parent {
			t.Fatalf("%s parent = %v, want %s", id, child.ParentSubagentID, parent)
		}
	}
	if child, ok := s.GetSubagent("parent", "ambient-child"); ok {
		t.Fatalf("unrelated child was discoverable: %#v", child)
	}
	if timeline, err := s.SubagentTimeline("parent", "ambient-child"); err != nil || len(timeline) != 0 {
		t.Fatalf("unrelated timeline = %#v, err=%v", timeline, err)
	}
	// A late file remains excluded until an already-owned transcript declares it.
	write(filepath.Join(sidecars, "agent-a-grandchild.jsonl"), declare("great-grandchild")+"\n"+declare("late"))
	late, ok := s.GetSubagent("parent", "late")
	if !ok || late.ParentSubagentID == nil || *late.ParentSubagentID != "grandchild" {
		t.Fatalf("late proven child = %#v, present=%v", late, ok)
	}
}
