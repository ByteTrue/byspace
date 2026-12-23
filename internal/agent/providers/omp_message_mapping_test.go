package providers

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPMessageEndMapsUnstreamedBlocksAlongsideStreamedText(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-1", timeline: []sdk.TimelineEntry{}, activeTextIdx: -1, activeThinkIdx: -1, toolIndex: map[string]int{}, toolArgs: map[string]any{}, frames: frozenFrames(nil), subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "responseId": "r1"}})
	s.handleEvent(map[string]any{"type": "message_update", "messageId": "r1", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "streamed "}})
	content := []any{
		map[string]any{"type": "text", "text": "streamed "},
		map[string]any{"type": "thinking", "thinking": "late reasoning"},
		map[string]any{"type": "toolCall", "id": "tool-1", "name": "read", "arguments": map[string]any{"path": "x"}},
	}
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "responseId": "r1", "content": content}})
	entries := s.Timeline()
	if len(entries) != 3 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Item.Text != "streamed " || entries[1].Item.Type != "reasoning" || entries[2].Item.Type != "tool_call" {
		t.Fatalf("mixed entries=%+v", entries)
	}
}

func TestOMPMessageEndDoesNotDuplicateStreamedThinking(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-1", timeline: []sdk.TimelineEntry{}, activeTextIdx: -1, activeThinkIdx: -1, toolIndex: map[string]int{}, toolArgs: map[string]any{}, frames: frozenFrames(nil), subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "thinking_delta", "delta": "thinking "}})
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "thinking", "thinking": "thinking "}, map[string]any{"type": "text", "text": "answer"}}}})
	entries := s.Timeline()
	if len(entries) != 2 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Item.Type != "reasoning" || entries[1].Item.Type != "assistant_message" {
		t.Fatalf("entries=%+v", entries)
	}
}
