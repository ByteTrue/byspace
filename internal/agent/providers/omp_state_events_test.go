package providers

import (
	"testing"
)

func TestOMPNativeModelAndThinkingEventsUpdateControls(t *testing.T) {
	s := &OMPManagedSession{providerID: "byomp", model: "openai/old", thinking: "medium", finish: closedSignal(), subs: map[int]func(map[string]any){}}
	events := make(chan map[string]any, 2)
	s.OnEvent(func(event map[string]any) { events <- event })
	s.handleEvent(map[string]any{"type": "model_changed", "model": map[string]any{"provider": "anthropic", "id": "sonnet"}})
	s.handleEvent(map[string]any{"type": "thinking_level_changed", "configured": "high", "thinkingLevel": "high"})
	if s.model != "anthropic/sonnet" || s.thinking != "high" {
		t.Fatalf("model=%q thinking=%q", s.model, s.thinking)
	}
	first := <-events
	second := <-events
	if first["type"] != "model_changed" || second["type"] != "thinking_option_changed" {
		t.Fatalf("events=%#v,%#v", first, second)
	}
}
