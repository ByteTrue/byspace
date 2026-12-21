package providers

import (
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
