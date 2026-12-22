package server

import (
	"strings"
	"testing"
)

func TestProviderSwitchQueuedSelectionAppliesAfterAnEarlierSwitch(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "switch", "first target turn", map[string]any{"provider": "target", "model": "base"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	sink := &recordingSink{}
	raw := request(t, map[string]any{"agentId": f.id, "modelId": "alt", "expectedProvider": "source"})
	f.server.handleSetAgentModel(t.Context(), sink, raw)
	if payload := responsePayload(t, sink); payload["accepted"] != false {
		t.Fatalf("stale source controls changed target: %+v", payload)
	}
	if ok, err := f.send(t, "next", "edited target turn", map[string]any{"provider": "target", "model": "alt", "thinkingOptionId": "high"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.record.ProviderHistory.Previous) != 1 {
		t.Fatal("same-provider queued turn created another switch")
	}
	for _, row := range read.rows {
		if row.Item.Type == "assistant_message" && strings.Contains(row.Item.Text, "edited target turn; model alt; thinking high") {
			return
		}
	}
	t.Fatal("queued target settings were ignored")
}
