package providers

import (
	"context"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

func TestOMPPromptEmitsOptimisticUserMessageOnce(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{}}
	s := &OMPManagedSession{transport: transport, finish: closedSignal(), pendingPromptResults: map[string]map[string]any{}, pendingPermissions: map[string]map[string]any{}, subs: map[int]func(map[string]any){}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}, activeTextIdx: -1, activeThinkIdx: -1}
	var events []map[string]any
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.SetNextOptimisticMessageID("client-1")
	if err := s.Prompt(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	if len(s.Timeline()) != 1 || s.Timeline()[0].Item.OptimisticMessageID != "client-1" {
		t.Fatalf("timeline=%+v", s.Timeline())
	}
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": "hello"}})
	if len(s.Timeline()) != 1 {
		t.Fatalf("provider echo duplicated user row: %+v", s.Timeline())
	}
	if len(events) == 0 || events[0]["type"] != "byspace_stream_timeline" {
		t.Fatalf("events=%#v", events)
	}
}
