package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func TestPiCatalogFollowsConfiguredLaunchCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_COMMAND", "")
	t.Setenv("PI_ACP_PI_COMMAND", filepath.Join(dir, "unused"))
	srv := newAgentCreateTestServer(t)
	script := filepath.Join(dir, "test catalog.cjs")
	const probe = `require('node:readline').createInterface({ input: process.stdin }).on('line', line => {
  const {id, type} = JSON.parse(line);
  const model = {provider: 'fixture', id: process.argv[2], name: 'Worker'};
  const data = type === 'get_available_models' ? {models: [model]} : {commands: [], model};
  console.log(JSON.stringify({type: 'response', command: type, id, success: true, data}));
});`
	if err := os.WriteFile(script, []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	for _, model := range []string{"worker", "reviewer"} {
		cfg := map[string]any{"command": []any{"node", script, model}}
		if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"pi": cfg}}); err != nil {
			t.Fatal(err)
		}
		requirePiModel(t, srv, dir, "fixture/"+model)
	}
}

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
