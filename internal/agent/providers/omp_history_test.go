package providers

import (
	"context"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPLoadNativeHistoryMapsMessagesInOrder(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"sessionId": "s1", "sessionName": "restored", "thinkingLevel": "high", "model": map[string]any{"id": "native-model"}, "messages": []any{
		map[string]any{"role": "user", "content": "hello"},
		map[string]any{"role": "assistant", "responseId": "r1", "content": []any{map[string]any{"type": "thinking", "thinking": "plan"}, map[string]any{"type": "text", "text": "answer"}}},
		map[string]any{"role": "toolResult", "toolCallId": "tool-1", "toolName": "read", "content": map[string]any{"content": "done"}},
	}}}
	s := &OMPManagedSession{transport: transport, timeline: []sdk.TimelineEntry{}, providerID: "omp"}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.model != "native-model" || s.thinking != "high" || s.sessionName != "restored" {
		t.Fatalf("state model=%q thinking=%q name=%q", s.model, s.thinking, s.sessionName)
	}
	entries := s.Timeline()
	if len(entries) != 4 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Item.Type != "user_message" || entries[1].Item.Type != "reasoning" || entries[2].Item.Type != "assistant_message" || entries[3].Item.Type != "tool_call" {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Seq != 1 || entries[3].Seq != 4 {
		t.Fatalf("sequence=%+v", entries)
	}
}
