package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestPiCatalogFollowsConfiguredLaunchCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_COMMAND", "")
	t.Setenv("PI_ACP_PI_COMMAND", filepath.Join(dir, "unused"))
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
	home := t.TempDir()
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"pi": map[string]any{"enabled": true, "command": []any{"node", script, "worker"}}},
	}); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, home)
	for _, model := range []string{"worker", "reviewer"} {
		cfg := map[string]any{"command": []any{"node", script, model}}
		if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"pi": cfg}}); err != nil {
			t.Fatal(err)
		}
		requirePiModel(t, srv, dir, "fixture/"+model)
	}
}

func TestCreateAgentValidatesLaunchSelectionBeforeWorktree(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	raw, err := json.Marshal(map[string]any{
		"requestId": "direct", "config": map[string]any{"cwd": t.TempDir()},
		"launchSelection": map[string]any{"provider": "mock", "model": "missing"},
		"worktree":        map[string]any{"mode": "branch-off", "newBranch": "worker"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	status := lastSessionPayload[struct{ Status, RequestID, Error string }](t, sink, "agent.create.response")
	if status.Status != "agent_create_failed" || status.RequestID != "direct" || status.Error != `unsupported model "missing" for provider "mock"` {
		t.Fatalf("create: %+v", status)
	}
}

func TestCreateAgentRejectsMixedLaunchSources(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	for _, tc := range []struct{ request, want string }{
		{`{"config":{"provider":""}}`, "provider id is required"},
		{`{"launchSelection":{"provider":""}}`, "provider id is required"},
		{`{"agentProfile":"Design","launchSelection":{"provider":"mock"}}`, "Agent profile conflicts with explicit launch settings"},
		{`{"config":{"providerOptions":{"reasoningEffort":"high"}},"launchSelection":{"provider":"mock"}}`, "Launch selection conflicts with explicit launch settings"},
		{`{"config":{"model":"other"},"launchSelection":{"provider":"mock"}}`, "Launch selection conflicts with explicit launch settings"},
	} {
		sink := &recordingSink{}
		srv.handleCreateAgent(t.Context(), sink, []byte(tc.request))
		status := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
		if status.Status != "agent_create_failed" || status.Error != tc.want {
			t.Fatalf("%s: %+v", tc.request, status)
		}
	}
}

func TestCreateAgentRejectsUnsupportedDirectComposerSelections(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_COMMAND", filepath.Join(dir, "unused"))
	for _, tc := range []struct {
		name   string
		config map[string]any
		want   string
	}{
		{name: "model", config: map[string]any{"model": "missing"}, want: "unsupported model"},
		{name: "thinking", config: map[string]any{"thinkingOptionId": "impossible"}, want: "unsupported thinking option"},
		{name: "feature", config: map[string]any{"featureValues": map[string]any{"not-a-control": true}}, want: "unsupported feature"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			srv := newAgentCreateTestServerAt(t, home)
			config := map[string]any{"cwd": t.TempDir(), "provider": "mock"}
			for key, value := range tc.config {
				config[key] = value
			}
			raw, err := json.Marshal(map[string]any{"requestId": "direct-" + tc.name, "config": config})
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			srv.handleCreateAgent(t.Context(), sink, raw)
			status := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
			if status.Status != "agent_create_failed" || !strings.Contains(status.Error, tc.want) {
				t.Fatalf("direct selection = %+v, want error containing %q", status, tc.want)
			}
			if records, err := srv.store.ListAgents(); err != nil || len(records) != 0 {
				t.Fatalf("rejected selection persisted agents: %v, %v", records, err)
			}
		})
	}
}

func TestCreateAgentAcceptsNativeComposerSettings(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	rec := createTestAgent(t, srv, map[string]any{
		"requestId": "composer",
		"config": map[string]any{
			"cwd": t.TempDir(), "provider": "mock",
			"providerOptions": map[string]any{"reasoningEffort": "high"},
			"featureValues":   map[string]any{"mockPromptRejections": 2},
		},
	})
	if rec.Config == nil || rec.Config.ProviderOptions["reasoningEffort"] != "high" || rec.Config.FeatureValues["mockPromptRejections"] != float64(2) {
		t.Fatalf("native settings lost: %+v", rec.Config)
	}
}

// The daemon accepts both keyed and array profile storage. Compare the launch seen
// by the provider with the ordinary create request sent by the composer.
func TestAgentProfileMatchesComposerLaunch(t *testing.T) {
	// The mock launch needs no Pi catalog. Do not let the startup probe spawn the
	// installed Pi launcher, whose child can outlive the temporary agent directory.
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_COMMAND", filepath.Join(dir, "unused"))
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
		{"type": "agent.create.request", "requestId": "profile", "agentProfile": "Design", "config": map[string]any{"cwd": cwd}},
		{"type": "agent.create.request", "requestId": "composer", "config": bundle},
	} {
		bundle["cwd"] = cwd
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		sink := &recordingSink{}
		srv.handleCreateAgent(t.Context(), sink, raw)
		status := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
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
