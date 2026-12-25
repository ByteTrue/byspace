package server

import (
	"context"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func chiefProviderTestConfig() map[string]any {
	return map[string]any{"providers": map[string]any{
		"work-opencode": map[string]any{"extends": "opencode", "label": "Work OpenCode"},
		"team-opencode": map[string]any{"extends": "work-opencode", "label": "Team OpenCode"},
		"work-pi":       map[string]any{"extends": "pi", "label": "Work Pi"},
		"team-pi":       map[string]any{"extends": "work-pi", "label": "Team Pi"},
		"chief-acp":     map[string]any{"extends": "acp", "label": "Chief ACP", "command": []any{"x", "acp"}},
	}}
}

func TestChiefProviderCapabilityFollowsConfiguredExtendsChain(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(chiefProviderTestConfig())
	ws, err := srv.chief.homeWorkspace()
	if err != nil || ws == nil {
		t.Fatalf("home workspace: %v", err)
	}

	for _, tc := range []struct {
		provider string
		mode     string
		wantMode string
	}{
		{"team-opencode", "yolo", "build"},
		{"team-opencode", "plan", "plan"},
		{"team-pi", "yolo", "yolo"},
	} {
		srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": tc.provider, "modeId": tc.mode}})
		if got := srv.chief.resolveChiefProvider(tc.provider); got != tc.provider {
			t.Fatalf("resolveChiefProvider(%q) = %q, want the configured alias", tc.provider, got)
		}
		rec := srv.chief.buildChiefAgentRecord(ws, "provider test", nil)
		if rec.Provider != tc.provider {
			t.Fatalf("provider = %q, want %q", rec.Provider, tc.provider)
		}
		if rec.Config == nil || rec.Config.ModeID == nil || *rec.Config.ModeID != tc.wantMode {
			t.Fatalf("mode = %#v, want %q", rec.Config, tc.wantMode)
		}
	}

	srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": "chief-acp"}})
	rec := srv.chief.buildChiefAgentRecord(ws, "unsupported", nil)
	if rec.Provider == "pi" || rec.Provider != "chief-acp" {
		t.Fatalf("unsupported provider silently degraded to %q", rec.Provider)
	}
	if _, err := srv.chief.createSideAgent("telegram:1", "unsupported"); err == nil || !strings.Contains(err.Error(), "chief-acp") {
		t.Fatalf("createSideAgent error = %v, want explicit unsupported provider rejection", err)
	}
}

func TestReloadReportsUnsupportedChiefProviderAndRetainsMainAgentProvider(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{
			"chief-acp": map[string]any{"extends": "acp", "label": "Chief ACP", "command": []any{"agent", "acp"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{"chief": map[string]any{"provider": "pi"}}); err != nil {
		t.Fatal(err)
	}
	main, _, err := srv.chief.resolveMainAgent()
	if err != nil || main == nil {
		t.Fatalf("resolve Main Agent: %v", err)
	}
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{"chief": map[string]any{"provider": "chief-acp"}}); err != nil {
		t.Fatal(err)
	}

	response := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	providerErr, ok := response["chiefProviderError"].(map[string]any)
	reason, reasonOK := providerErr["reason"].(string)
	if !ok || !reasonOK || providerErr["provider"] != "chief-acp" || !strings.Contains(reason, "not supported") || providerErr["mainAgentRetained"] != true {
		t.Fatalf("chiefProviderError = %v", response["chiefProviderError"])
	}
	stored, err := srv.Store().GetAgent(main.ID)
	if err != nil || stored == nil || stored.Provider != "pi" {
		t.Fatalf("Main Agent = %+v, err = %v; want existing Pi provider retained", stored, err)
	}
}

func TestDaemonConfigRejectsUnsupportedChiefProviderAndAcceptsAliases(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	response := availabilityRPC(t, srv, t.Context(), "set_daemon_config_request", map[string]any{
		"config": chiefProviderTestConfig(),
	})
	if response["error"] != nil {
		t.Fatalf("provider config rejected: %v", response["error"])
	}
	response = availabilityRPC(t, srv, t.Context(), "set_daemon_config_request", map[string]any{
		"config": map[string]any{"chief": map[string]any{"provider": "chief-acp"}},
	})
	if errText, _ := response["error"].(string); !strings.Contains(errText, "chief") || !strings.Contains(errText, "chief-acp") {
		t.Fatalf("unsupported Chief provider error = %v", response["error"])
	}
	saved, _ := srv.store.LoadDaemonConfig()["chief"].(map[string]any)
	if saved["provider"] == "chief-acp" {
		t.Fatal("unsupported Chief provider was persisted")
	}
	response = availabilityRPC(t, srv, t.Context(), "set_daemon_config_request", map[string]any{
		"config": map[string]any{"chief": map[string]any{"provider": "team-opencode", "modeId": "yolo"}},
	})
	if response["error"] != nil {
		t.Fatalf("chained Chief alias rejected: %v", response["error"])
	}
}

func TestChiefWorkspaceCreateAcceptsDerivedProviderProtocol(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(chiefProviderTestConfig())
	ws, err := srv.chief.homeWorkspace()
	if err != nil || ws == nil {
		t.Fatalf("home workspace: %v", err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		return &snapshotCapabilitySession{MockSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd})}, nil
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(context.Background(), sink, request(t, map[string]any{
		"requestId":   "derived-chief",
		"workspaceId": ws.WorkspaceID,
		"config":      map[string]any{"provider": "team-pi", "cwd": ws.Cwd},
	}))
	created := lastSessionPayload[struct {
		Status  string `json:"status"`
		AgentID string `json:"agentId"`
		Error   string `json:"error"`
	}](t, sink, "status")
	if created.Status != "agent_created" || created.AgentID == "" {
		t.Fatalf("derived Chief provider create failed: %+v", created)
	}
	rec, err := srv.store.GetAgent(created.AgentID)
	if err != nil || rec == nil || rec.Provider != "team-pi" {
		t.Fatalf("stored agent = %+v, err = %v", rec, err)
	}
}
