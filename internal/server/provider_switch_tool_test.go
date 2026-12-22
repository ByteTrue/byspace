package server

import "testing"

func TestProviderSwitchDoesNotMergeReusedNativeToolIDs(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "source-tool", "/tool", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	if ok, err := f.send(t, "target-tool", "/tool", map[string]any{"provider": "target"}, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	sink := &recordingSink{}
	f.server.handleFetchAgentTimeline(t.Context(), sink, request(t, map[string]any{"agentId": f.id, "projection": "projected"}))
	result := lastSessionPayload[struct {
		Entries []struct {
			Item struct {
				Type   string `json:"type"`
				CallID string `json:"callId"`
			} `json:"item"`
		} `json:"entries"`
	}](t, sink, "fetch_agent_timeline_response")
	count := 0
	for _, row := range result.Entries {
		if row.Item.Type == "tool_call" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("reused native IDs merged tools across providers: %d", count)
	}
}
