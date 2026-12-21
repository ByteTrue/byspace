package providers

import (
	"context"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
	"time"
)

func TestOMPMapsLiveTelemetry(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-1", status: "running", finish: make(chan struct{}), timeline: []sdk.TimelineEntry{}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}, subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "auto_compaction_start", "reason": "threshold", "action": "compact"})
	s.handleEvent(map[string]any{"type": "auto_compaction_end", "result": map[string]any{"tokensBefore": float64(1200)}, "aborted": false, "willRetry": true})
	s.handleEvent(map[string]any{"type": "notice", "level": "warning", "message": "provider notice"})
	s.handleEvent(map[string]any{"type": "goal_updated", "goal": map[string]any{"id": "goal-1", "objective": "ship it", "status": "active"}})
	s.handleEvent(map[string]any{"type": "todo_reminder", "todos": []any{map[string]any{"content": "write tests", "status": "in_progress"}}})
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "custom", "customType": "visible-record", "display": true, "content": "custom body"}})
	if len(s.Timeline()) < 5 {
		t.Fatalf("timeline=%+v", s.Timeline())
	}
	types := map[string]bool{}
	for _, entry := range s.Timeline() {
		types[entry.Item.Type] = true
	}
	for _, want := range []string{"compaction", "notification", "todo", "custom_message"} {
		if !types[want] {
			t.Fatalf("timeline types=%v, missing %q", types, want)
		}
	}
}

func TestOMPNativeSlashCommandsUseControlRPCs(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"enabled": true}, requests: make(chan map[string]any, 2)}
	s := &OMPManagedSession{transport: transport, status: "idle", finish: closedSignal(), timeline: []sdk.TimelineEntry{}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}, subs: map[int]func(map[string]any){}}
	if err := s.Prompt(context.Background(), "/compact keep notes", nil); err != nil {
		t.Fatal(err)
	}
	request := <-transport.requests
	if request["type"] != "compact" || request["customInstructions"] != "keep notes" {
		t.Fatalf("request=%#v", request)
	}
	if err := s.Prompt(context.Background(), "/autocompact on", nil); err != nil {
		t.Fatal(err)
	}
	request = <-transport.requests
	if request["type"] != "set_auto_compaction" || request["enabled"] != true {
		t.Fatalf("request=%#v", request)
	}
}

func TestOMPSubagentSubscriptionRequestsEventStream(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{}, requests: make(chan map[string]any, 1)}
	if err := subscribeOMPSubagents(context.Background(), transport); err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-transport.requests:
		if request["type"] != "set_subagent_subscription" || request["level"] != "events" {
			t.Fatalf("request=%#v", request)
		}
	case <-time.After(time.Second):
		t.Fatal("subscription request not sent")
	}
}

func TestOMPNativeTurnEventsCarryOwnedTurnIdentity(t *testing.T) {
	s := &OMPManagedSession{turnID: "turn-owned", turnToken: "token-owned", status: "running", finish: make(chan struct{}), subs: map[int]func(map[string]any){}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}}
	events := make([]map[string]any, 0, 2)
	s.OnEvent(func(event map[string]any) { events = append(events, event) })
	s.handleEvent(map[string]any{"type": "turn_start"})
	s.handleEvent(map[string]any{"type": "agent_end", "isTerminal": true, "willRetry": false})
	if len(events) != 2 || events[0]["type"] != "byspace_turn_started" || events[1]["type"] != "byspace_turn_completed" {
		t.Fatalf("events=%#v", events)
	}
}

func TestOMPRewindUsesNativeBranch(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{}, requests: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, status: "idle", finish: closedSignal()}
	if err := s.RewindConversation(context.Background(), "entry-1"); err != nil {
		t.Fatal(err)
	}
	request := <-transport.requests
	if request["type"] != "branch" || request["entryId"] != "entry-1" {
		t.Fatalf("request=%#v", request)
	}
}
