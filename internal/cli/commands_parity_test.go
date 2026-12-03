package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestAgentReloadWaitsForRefreshed(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "refresh_agent_request" || req["agentId"] != "agent-1" {
			t.Fatalf("unexpected reload request: %+v", req)
		}
		return mockChiefResponse{
			MessageType: "status",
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
