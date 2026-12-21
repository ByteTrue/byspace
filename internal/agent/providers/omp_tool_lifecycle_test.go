package providers

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPToolArgsAreClearedAfterTerminalFlush(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-1", timeline: []sdk.TimelineEntry{}, toolIndex: map[string]int{}, toolArgs: map[string]any{}, frames: frozenFrames(nil)}
	s.updateToolCallLocked(map[string]any{"toolCallId": "tool-1", "toolName": "read", "args": map[string]any{"path": "old.txt"}}, "running", nil, nil)
	if _, ok := s.toolArgs["tool-1"]; !ok {
		t.Fatal("running tool args missing")
	}
	s.updateToolCallLocked(map[string]any{"toolCallId": "tool-1", "toolName": "read", "result": map[string]any{"content": "done"}}, "completed", map[string]any{"content": "done"}, nil)
	if _, ok := s.toolArgs["tool-1"]; ok {
		t.Fatalf("terminal tool args retained: %#v", s.toolArgs)
	}
}

func TestOMPFailedToolArgsAreClearedAfterTerminalFlush(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-1", timeline: []sdk.TimelineEntry{}, toolIndex: map[string]int{}, toolArgs: map[string]any{}, frames: frozenFrames(nil)}
	s.updateToolCallLocked(map[string]any{"toolCallId": "tool-1", "toolName": "bash", "args": map[string]any{"command": "false"}}, "running", nil, nil)
	s.updateToolCallLocked(map[string]any{"toolCallId": "tool-1", "toolName": "bash"}, "failed", map[string]any{"content": "failed"}, "failed")
	if _, ok := s.toolArgs["tool-1"]; ok {
		t.Fatalf("failed tool args retained: %#v", s.toolArgs)
	}
}
