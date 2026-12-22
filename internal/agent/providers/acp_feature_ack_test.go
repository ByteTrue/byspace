package providers

import (
	"strings"
	"testing"
)

func TestACPFeatureControlRequiresNativeAcknowledgement(t *testing.T) {
	s, wire, peer := acpAbortPipe(t)
	t.Cleanup(s.frames.Stop)
	first := <-wire
	if err := peer.Encode(map[string]any{"id": first["id"], "result": map[string]any{"stopReason": "end_turn"}}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.configOptions = []any{map[string]any{"id": "fast", "category": "fast", "type": "select", "currentValue": "off", "options": []any{map[string]any{"value": "off"}, map[string]any{"value": "on"}}}}
	s.mu.Unlock()
	var session ManagedSession = s
	applier, ok := session.(FeatureValueApplier)
	if !ok {
		t.Fatal("ACP feature control has no acknowledged apply path")
	}
	done := make(chan error, 1)
	go func() { done <- applier.ApplyFeatureValues(t.Context(), map[string]any{"fast": "on"}) }()
	req := <-wire
	if req["method"] != "session/set_config_option" {
		t.Fatalf("request=%v", req)
	}
	select {
	case err := <-done:
		t.Fatalf("control completed before native ACK: %v", err)
	default:
	}
	if err := peer.Encode(map[string]any{"id": req["id"], "error": map[string]any{"code": -32602, "message": "controlled feature refusal"}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "controlled feature refusal") {
		t.Fatalf("refusal lost: %v", err)
	}
}
