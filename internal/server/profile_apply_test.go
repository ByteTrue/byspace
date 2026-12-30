package server

import (
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestProfileApplyDerivedOMPModeAndProviderGuard(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const provider = "profile-omp"
	home := t.TempDir()
	command := []string{binary, "-test.run=^TestNativeOMPControlPeer$", "--"}
	configureFactoryTestProvider(t, home, provider, "omp", command, map[string]any{"BYSPACE_OMP_CONTROL_PEER": "1"})
	srv := newFactoryTestServer(t, home)
	rec := coldAgent(t, srv, "agt_profile_omp", provider)
	mode := "ask"
	rec.Config = &store.AgentConfig{ModeID: &mode}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		requireConfiguredFactoryLaunch(t, cfg, provider, command)
		cfg.MCPServers = nil
		return providers.StartProviderSession(cfg)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ expected, mode, reason string }{
		{provider, "write", "fixed at launch"},
		{provider, "unknown", "unsupported OMP mode"},
		{"other", "write", "provider"},
	} {
		sink := &recordingSink{}
		srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "expectedProvider": tc.expected, "config": map[string]any{"modeId": tc.mode}}))
		reply := responsePayload(t, sink)
		if reply["accepted"] != false || !strings.Contains(strings.ToLower(reply["error"].(string)), strings.ToLower(tc.reason)) {
			t.Fatalf("%+v: %v", tc, reply)
		}
		current := mp.recordSnapshot()
		if current.Config.ModeID == nil || *current.Config.ModeID != "ask" {
			t.Fatalf("mode changed: %+v", current.Config)
		}
	}
}

func TestProfileApplyCannotTargetAnotherWorkspace(t *testing.T) {
	f := newSessionScopeFixture(t)
	expectScopedAccessDenied(t, f, map[string]any{
		"type": "agent.config.apply.request", "requestId": "profile-out-of-scope", "agentId": f.agentB.ID,
		"expectedProvider": f.agentB.Provider, "config": map[string]any{"modeId": "ask"},
	})
}
