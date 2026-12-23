package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPSubagentLifecycleAndProgress(t *testing.T) {
	s := &OMPManagedSession{providerID: "byomp", subagents: map[string]sdk.SubagentDescriptor{}}
	s.handleEvent(map[string]any{"type": "subagent_lifecycle", "payload": map[string]any{"id": "child-1", "agent": "explore", "description": "Find usages", "status": "started", "sessionFile": "/tmp/child.jsonl", "parentToolCallId": "tool-1", "index": 2}})
	children := s.ListSubagents("parent-agent")
	if len(children) != 1 || children[0].ParentAgentID != "parent-agent" || children[0].ID != "child-1" || children[0].Status != "running" || children[0].SessionFile != "/tmp/child.jsonl" || children[0].ToolCallID == nil || *children[0].ToolCallID != "tool-1" {
		t.Fatalf("children=%+v", children)
	}
	s.handleEvent(map[string]any{"type": "subagent_progress", "payload": map[string]any{"agent": "explore", "task": "Inspect provider code", "progress": map[string]any{"id": "child-1", "status": "running", "description": "Read provider mappings", "resolvedModel": "model-x"}}})
	child, ok := s.GetSubagent("parent-agent", "child-1")
	if !ok || child.Description == nil || *child.Description != "Read provider mappings" || child.Model == nil || *child.Model != "model-x" || child.Title == nil || *child.Title != "explore · model-x" {
		t.Fatalf("child=%+v, ok=%t", child, ok)
	}
	s.handleEvent(map[string]any{"type": "subagent_lifecycle", "payload": map[string]any{"id": "child-1", "agent": "explore", "status": "completed"}})
	child, _ = s.GetSubagent("parent-agent", "child-1")
	if child.Status != "completed" {
		t.Fatalf("terminal child status=%q", child.Status)
	}
}

func mustJSONProvider(t *testing.T, value any) string {
	t.Helper()
	bytes, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes)
}

func TestOMPHistoryRecoversChildStatusAndNativeTimeline(t *testing.T) {
	childPath := filepath.Join(t.TempDir(), "child.jsonl")
	grandchildPath := filepath.Join(t.TempDir(), "grandchild.jsonl")
	writeRecords := func(path string, records ...map[string]any) {
		t.Helper()
		lines := make([]string, 0, len(records))
		for _, record := range records {
			line, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(line))
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRecords(grandchildPath,
		map[string]any{"type": "session", "id": "grandchild-1", "cwd": "/repo"},
		map[string]any{"type": "message", "timestamp": "2025-02-03T04:05:08Z", "message": map[string]any{"role": "user", "content": "nested"}},
	)
	writeRecords(childPath,
		map[string]any{"type": "session", "id": "child-1", "cwd": "/repo"},
		map[string]any{"type": "message", "timestamp": "2025-02-03T04:05:06Z", "message": map[string]any{"role": "user", "content": "inspect"}},
		map[string]any{"type": "message", "timestamp": "2025-02-03T04:05:07Z", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "found it"}}}},
		map[string]any{"type": "subagent_lifecycle", "timestamp": "2025-02-03T04:05:08Z", "payload": map[string]any{"id": "grandchild-1", "agent": "search", "status": "failed", "sessionFile": grandchildPath, "parentSubagentId": "child-1"}},
	)
	transport := &ompTestTransport{response: map[string]any{"sessionId": "parent", "sessionFile": "parent.jsonl", "messages": []any{
		map[string]any{"type": "subagent_lifecycle", "timestamp": "2025-02-03T04:05:05Z", "payload": map[string]any{"id": "child-1", "agent": "explore", "status": "completed", "sessionFile": childPath}},
	}}}
	s := &OMPManagedSession{transport: transport, providerID: "derived-omp", timeline: []sdk.TimelineEntry{}, subagents: map[string]sdk.SubagentDescriptor{}}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	children := s.ListSubagents("parent")
	if len(children) != 2 {
		t.Fatalf("recovered children=%+v", children)
	}
	var grandchild sdk.SubagentDescriptor
	for _, child := range children {
		if child.ID == "grandchild-1" {
			grandchild = child
		}
	}
	if grandchild.Status != "failed" || grandchild.ParentSubagentID == nil || *grandchild.ParentSubagentID != "child-1" {
		t.Fatalf("recovered nested child=%+v", grandchild)
	}
	rows, err := s.SubagentTimeline("parent", "child-1")
	if err != nil || len(rows) != 2 || rows[0].Item.Text != "inspect" || rows[1].Item.Text != "found it" || rows[0].Timestamp != "2025-02-03T04:05:06Z" {
		t.Fatalf("child history=%+v err=%v", rows, err)
	}
}
