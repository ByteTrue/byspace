package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestAgentReloadWaitsForRefreshed(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "agent.refresh.request" || req["agentId"] != "agent-1" {
			t.Fatalf("unexpected reload request: %+v", req)
		}
		return mockChiefResponse{
			MessageType: "agent.refresh.response",
			Payload: map[string]any{
				"status":       "agent_refreshed",
				"agentId":      "agent-1",
				"timelineSize": 3,
			},
		}
	})

	var stdout bytes.Buffer
	if err := runAgentReload([]string{"--addr", mock.addr, "agent-1"}, &stdout); err != nil {
		t.Fatalf("reload failed after agent_refreshed: %v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "reloaded agent-1") {
		t.Fatalf("reload output = %q", got)
	}
}

func TestAgentImportWaitsForResumed(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "agent.import.request" || req["providerHandleId"] != "/tmp/session.jsonl" {
			t.Fatalf("unexpected import request: %+v", req)
		}
		return mockChiefResponse{
			MessageType: "agent.import.response",
			Payload: map[string]any{
				"status":       "agent_resumed",
				"agentId":      "agent-1",
				"requestId":    req["requestId"],
				"timelineSize": 0,
			},
		}
	})

	var stdout bytes.Buffer
	if err := runAgentImport([]string{"--addr", mock.addr, "--cwd", "/tmp", "/tmp/session.jsonl"}, &stdout); err != nil {
		t.Fatalf("import failed after agent_resumed: %v", err)
	}
	if got := strings.TrimSpace(stdout.String()); got != "agent-1" {
		t.Fatalf("import output = %q, want agent-1", got)
	}
}
