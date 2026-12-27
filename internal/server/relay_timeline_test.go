package server

import (
	"encoding/json"
	"testing"

	"github.com/coder/websocket"
)

func TestRelayRecoversConcurrentToolsAcrossPages(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	workDir := t.TempDir()
	srv, observed, relayURL, ctx, cancel := startObservedDaemon(t, Options{})
	defer cancel()
	local := newLocalTestClient(t, ctx, srv)

	raw, err := json.Marshal(map[string]any{"type": "session", "message": map[string]any{
		"type": "agent.create.request", "requestId": "create", "initialPrompt": "emit 1 coalesced agent stream updates",
		"config": map[string]any{"provider": "mock", "cwd": workDir},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := local.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	created := readUntilSessionType(t, ctx, local, "agent.create.response", "agent_created")
	agentID, _ := created["agentId"].(string)
	if agentID == "" {
		t.Fatalf("create response has no agent: %+v", created)
	}
	finished := localRequest(t, ctx, local, "agent.wait_for_finish.request", map[string]any{
		"requestId": "wait-first", "agentId": agentID, "timeoutMs": 3000,
	})
	if finished["status"] != "idle" {
		t.Fatalf("first turn did not finish: %+v", finished)
	}

	first := newRelayTestClient(t, ctx, relayURL, srv, "agent-first")
	first.hello(t, ctx, "remote-first")
	initial := first.request(t, ctx, "agent.timeline.get.request", map[string]any{
		"requestId": "timeline-first", "agentId": agentID,
	})
	initialEntries, _ := initial["entries"].([]any)
	if len(initialEntries) != 2 {
		t.Fatalf("initial timeline = %+v, want user/assistant", initialEntries)
	}
	endCursor, _ := initial["endCursor"].(map[string]any)
	first.close(t, ctx)
	if err := observed.waitDataSocketClosed(ctx, "agent-first"); err != nil {
		t.Fatal(err)
	}

	// The local turn runs while no remote data socket exists.
	localRequest(t, ctx, local, "agent.message.send.request", map[string]any{
		"requestId": "overlap", "agentId": agentID, "text": "replay overlapping tool calls",
	})
	finished = localRequest(t, ctx, local, "agent.wait_for_finish.request", map[string]any{
		"requestId": "wait-overlap", "agentId": agentID, "timeoutMs": 3000,
	})
	if finished["status"] != "idle" {
		t.Fatalf("offline turn: %v", finished)
	}
	second := newRelayTestClient(t, ctx, relayURL, srv, "agent-second")
	second.hello(t, ctx, "remote-second")
	defer second.close(t, ctx)
	fetch := func(direction string, cursor any, limit int) map[string]any {
		return second.request(t, ctx, "agent.timeline.get.request", map[string]any{
			"requestId": direction, "agentId": agentID, "direction": direction,
			"projection": "projected", "cursor": cursor, "limit": limit,
		})
	}
	page := fetch("after", endCursor, 40)
	entries := page["entries"].([]any)
	if len(entries) != 4 {
		t.Fatalf("expected four projected entries, got %v", entries)
	}
	for i, kind := range []string{"user_message", "tool_call", "tool_call", "assistant_message"} {
		item := entries[i].(map[string]any)["item"].(map[string]any)
		if item["type"] != kind {
			t.Fatalf("row %d: %v", i, item)
		}
		if kind == "tool_call" && item["status"] != "completed" {
			t.Fatalf("incomplete tool: %v", item)
		}
		if kind == "assistant_message" && item["text"] != "Both commands finished." {
			t.Fatalf("missing reply: %v", item)
		}
	}

	// Split between the tools. The older tool finished after the newer one.
	tail := fetch("tail", nil, 2)
	start := tail["startCursor"].(map[string]any)
	older := fetch("before", start, 40)
	if older["endCursor"].(map[string]any)["seq"].(float64) != start["seq"].(float64)-1 || len(older["entries"].([]any)) != 4 || older["hasOlder"] != false {
		t.Fatalf("incomplete older history: %v", older)
	}
}
