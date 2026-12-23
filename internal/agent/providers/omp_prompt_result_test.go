package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOMPPromptResultErrorEndsTurn(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"requestId": "prompt-1"}}
	s := &OMPManagedSession{transport: transport, finish: closedSignal(), pendingPromptResults: map[string]map[string]any{}, pendingPermissions: map[string]map[string]any{}, subs: map[int]func(map[string]any){}}
	// Prompt needs a fresh open finish signal and initialized runtime state.
	s.finish = make(chan struct{})
	s.status = "idle"
	if err := s.Prompt(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	s.handleEvent(map[string]any{"type": "prompt_result", "id": "prompt-1", "agentInvoked": false, "status": "error", "error": "no API key"})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.WaitForFinish(ctx); err == nil || !errors.Is(err, errors.New("no API key")) {
		if err == nil || err.Error() != "no API key" {
			t.Fatalf("wait error=%v", err)
		}
	}
	if s.Status() != "idle" {
		t.Fatalf("status=%q", s.Status())
	}
}

func TestOMPPromptResultBeforeAckIsCorrelated(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"requestId": "prompt-2"}}
	s := &OMPManagedSession{transport: transport, finish: closedSignal(), pendingPromptResults: map[string]map[string]any{}, pendingPermissions: map[string]map[string]any{}, subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "prompt_result", "id": "prompt-2", "agentInvoked": false, "status": "error", "error": "rejected"})
	if len(s.pendingPromptResults) != 1 {
		t.Fatalf("pending=%#v", s.pendingPromptResults)
	}
	s.finish = make(chan struct{})
	s.status = "idle"
	if err := s.Prompt(context.Background(), "hello", nil); err == nil || err.Error() != "rejected" {
		t.Fatalf("prompt error=%v", err)
	}
}
