package server

import (
	"encoding/json"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

// The daemon accepts both keyed and array profile storage. Compare the launch seen
// by the provider with the ordinary create request sent by the composer.
func TestAgentProfileMatchesComposerLaunch(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	srv := newAgentCreateTestServer(t)
	bundle := map[string]any{"provider": "mock", "model": "ten-second-stream", "modeId": "approval-test", "thinkingOptionId": "high", "featureValues": map[string]any{"mockAssistantResponse": "ready"}, "systemPrompt": "Review layout."}
	srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": map[string]any{"Design": bundle}, "appendSystemPrompt": "Host rule."})
	var launches []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launches = append(launches, cfg)
		return providers.StartProviderSession(cfg)
	}
	cwd := t.TempDir()
	for _, req := range []map[string]any{
		{"type": "create_agent_request", "requestId": "profile", "agentProfile": "Design", "config": map[string]any{"cwd": cwd}},
		{"type": "create_agent_request", "requestId": "composer", "config": bundle},
	} {
		bundle["cwd"] = cwd
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		sink := &recordingSink{}
		srv.handleCreateAgent(t.Context(), sink, raw)
		status := lastSessionPayload[struct{ Status, Error string }](t, sink, "status")
		if status.Status != "agent_created" {
			t.Fatalf("%s: %+v", req["requestId"], status)
		}
	}
	if len(launches) != 2 {
		t.Fatalf("launched %d agents", len(launches))
	}
	for i, launch := range launches {
		if launch.Provider != "mock" || launch.Model != "ten-second-stream" || launch.ModeID != "approval-test" || launch.ThinkingOptionID != "high" || launch.FeatureValues["mockAssistantResponse"] != "ready" || launch.SystemPrompt != "Review layout.\n\nHost rule." {
			t.Fatalf("launch %d: %s %s %v %v %v %q", i, launch.Provider, launch.Model, launch.ModeID, launch.ThinkingOptionID, launch.FeatureValues, launch.SystemPrompt)
		}
	}
}
