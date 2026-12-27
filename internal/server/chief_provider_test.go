package server

import (
	"context"
	"slices"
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
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{"chief": map[string]any{"provider": "chief-acp", "workspace": t.TempDir()}}); err != nil {
		t.Fatal(err)
	}

	response := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	providerErr, ok := response["chiefProviderError"].(map[string]any)
	reason, reasonOK := providerErr["reason"].(string)
	retained, retainedOK := providerErr["mainAgentRetained"].(bool)
	if !ok || !reasonOK || !retainedOK || providerErr["provider"] != "chief-acp" || providerErr["code"] != "chief_provider_unsupported" || !strings.Contains(reason, "pi-rpc") || !retained {
		t.Fatalf("chiefProviderError = %v", response["chiefProviderError"])
	}
	applied, _ := response["appliedPaths"].([]any)
	if slices.Contains(applied, "daemon.chief.provider") {
		t.Fatalf("rejected Chief selection reported as applied: %v", applied)
	}
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range workspaces {
		if ws.WorkspaceID == main.WorkspaceID && ws.Cwd != main.Cwd {
			t.Fatalf("rejected reload moved the Home workspace from %q to %q", main.Cwd, ws.Cwd)
		}
	}
	stored, err := srv.Store().GetAgent(main.ID)
	if err != nil || stored == nil || stored.Provider != "pi" {
		t.Fatalf("Main Agent = %+v, err = %v; want existing Pi provider retained", stored, err)
	}
}

func TestReloadRejectsMalformedChiefProviderInsteadOfSwitchingToPi(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	if err := srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": "opencode"}}); err != nil {
		t.Fatal(err)
	}
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": 42}}); err != nil {
		t.Fatal(err)
	}
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	failure, _ := response["chiefProviderError"].(map[string]any)
	if failure["code"] != "invalid_chief_config" || failure["mainAgentRetained"] != true {
		t.Fatalf("expected a rejected Chief provider, got %v", response)
	}
	stored, err := srv.store.GetAgent(main.ID)
	if err != nil || stored == nil || stored.Provider != "opencode" {
		t.Fatalf("Main Agent = %+v, err = %v; want existing OpenCode provider retained", stored, err)
	}
}

func TestReloadRejectsMalformedChiefSettingsAndRetriesAfterRepair(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	chief := map[string]any{"provider": "opencode", "workspace": 42}
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{"config": map[string]any{"chief": chief}})
	failure, _ := response["providerError"].(map[string]any)
	if failure["code"] != "invalid_chief_config" || failure["mainAgentRetained"] != nil {
		t.Errorf("expected structured refusal at save: %v (error: %v)", failure, response["error"])
	}
	if err := srv.store.SaveDaemonConfig(map[string]any{"chief": chief}); err != nil {
		t.Fatal(err)
	}
	reload := func() map[string]any {
		return availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	}
	rejected := reload()
	failure, _ = rejected["chiefProviderError"].(map[string]any)
	reason, _ := failure["reason"].(string)
	applied, _ := rejected["appliedPaths"].([]any)
	if failure["code"] != "invalid_chief_config" || !strings.Contains(reason, "chief.workspace") || slices.Contains(applied, "daemon.chief.provider") || slices.Contains(applied, "daemon.chief.workspace") {
		t.Fatalf("expected whole Chief block to be rejected: %v", rejected)
	}
	if err := srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"workspace": t.TempDir()}}); err != nil {
		t.Fatal(err)
	}
	repaired := reload()
	applied, _ = repaired["appliedPaths"].([]any)
	if repaired["chiefProviderError"] != nil || !slices.Contains(applied, "daemon.chief.provider") || !slices.Contains(applied, "daemon.chief.workspace") {
		t.Fatalf("expected whole Chief block to be applied after repair: %v", repaired)
	}
}

func TestReloadReportsBothProviderAndChiefErrors(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	if err := srv.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{"work": map[string]any{"extends": "pi", "enabled": "yes"}},
		"chief":     map[string]any{"provider": "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	failure, _ := response["chiefProviderError"].(map[string]any)
	if restart, _ := response["restartRequiredPaths"].([]any); len(restart) != 0 {
		t.Errorf("rejected provider settings must not require restart: %v", restart)
	}
	if response["providerConfigError"] == nil || failure["code"] != "chief_provider_unsupported" || failure["provider"] != "claude" || failure["mainAgentRetained"] != false {
		t.Fatalf("expected both validation failures: %v", response)
	}
}

func TestReloadRetriesRejectedProviderAndChiefChangesAfterRepair(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	if err := srv.store.SaveDaemonConfig(map[string]any{
		"providers":          map[string]any{"work": map[string]any{"extends": "pi", "enabled": "yes"}},
		"chief":              map[string]any{"provider": "work"},
		"idleRuntimeCleanup": false,
	}); err != nil {
		t.Fatal(err)
	}
	reload := func() map[string]any {
		return availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	}
	failed := reload()
	failure, _ := failed["providerConfigError"].(map[string]any)
	applied, _ := failed["appliedPaths"].([]any)
	if failure["provider"] != "work" || failure["code"] != "invalid_provider_config" || !slices.Contains(applied, "agents.idleRuntimeCleanup") {
		t.Fatalf("expected independent setting to apply and provider validation to fail: %v", failed)
	}
	if slices.Contains(applied, "agents.providers.work.extends") || slices.Contains(applied, "daemon.chief.provider") {
		t.Fatalf("rejected changes reported as applied: %v", applied)
	}
	if err := srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": map[string]any{"enabled": true}}}); err != nil {
		t.Fatal(err)
	}
	repaired := reload()
	applied, _ = repaired["appliedPaths"].([]any)
	if repaired["providerConfigError"] != nil || repaired["chiefProviderError"] != nil || !slices.Contains(applied, "agents.providers.work.extends") || !slices.Contains(applied, "daemon.chief.provider") || slices.Contains(applied, "agents.idleRuntimeCleanup") {
		t.Fatalf("reload did not apply previously rejected changes after repair: %v", repaired)
	}
}

func TestReloadDoesNotClaimMainAgentRetentionWhenNoneExists(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"chief-acp": map[string]any{"extends": "acp", "command": []any{"agent", "acp"}}},
		"chief":     map[string]any{"provider": "chief-acp"},
	}); err != nil {
		t.Fatal(err)
	}
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", map[string]any{})
	providerErr, ok := response["chiefProviderError"].(map[string]any)
	if !ok || providerErr["provider"] != "chief-acp" || providerErr["mainAgentRetained"] != false {
		t.Fatalf("chiefProviderError = %v, want no retained Main Agent", response["chiefProviderError"])
	}
}

func TestDaemonConfigRejectsUnsupportedChiefProviderAndAcceptsAliases(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{
		"config": chiefProviderTestConfig(),
	})
	if response["error"] != nil {
		t.Fatalf("provider config rejected: %v", response["error"])
	}
	response = availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{
		"config": map[string]any{"chief": map[string]any{"provider": "chief-acp"}},
	})
	if errText, _ := response["error"].(string); !strings.Contains(errText, "chief") || !strings.Contains(errText, "chief-acp") {
		t.Fatalf("unsupported Chief provider error = %v", response["error"])
	}
	failure, _ := response["providerError"].(map[string]any)
	if failure["code"] != "chief_provider_unsupported" || failure["provider"] != "chief-acp" || failure["mainAgentRetained"] != nil {
		t.Fatalf("unexpected Chief write failure: %v", failure)
	}
	saved, _ := srv.store.LoadDaemonConfig()["chief"].(map[string]any)
	if saved["provider"] == "chief-acp" {
		t.Fatal("unsupported Chief provider was persisted")
	}
	response = availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{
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
	}](t, sink, "agent.create.response")
	if created.Status != "agent_created" || created.AgentID == "" {
		t.Fatalf("derived Chief provider create failed: %+v", created)
	}
	rec, err := srv.store.GetAgent(created.AgentID)
	if err != nil || rec == nil || rec.Provider != "team-pi" {
		t.Fatalf("stored agent = %+v, err = %v", rec, err)
	}
}
