package server

import (
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func acpSelectorServer(t *testing.T, provider, failure string) *Server {
	t.Helper()
	srv := newAgentCreateTestServer(t)
	script, err := filepath.Abs("../agent/providers/testdata/acp-model-selector.cjs")
	if err != nil {
		t.Fatal(err)
	}
	configured := map[string]any{}
	for _, id := range []string{"claude", "codex", "opencode", "pi", "mock"} {
		configured[id] = map[string]any{"enabled": false}
	}
	configured[provider] = map[string]any{"extends": "acp", "command": []any{"node", script, failure}}
	srv.store.SaveDaemonConfig(map[string]any{"providers": configured})
	return srv
}

func TestACPSelectorDaemonCatalogAndProfileLaunch(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity", "work-agy"} {
		t.Run(provider, func(t *testing.T) {
			base := provider
			if provider == "work-agy" {
				base = "agy"
			}
			srv := acpSelectorServer(t, base, "ok")
			if provider != base {
				srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{provider: map[string]any{"extends": base}}})
			}
			cwd := t.TempDir()
			catalog := srv.buildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), cwd, []string{provider})
			var models []sdk.CatalogModel
			for _, entry := range catalog.entries {
				if entry["provider"] == provider {
					models, _ = entry["models"].([]sdk.CatalogModel)
				}
			}
			if len(models) != 6 || models[0].ID != "gemini-4-neon" || models[0].DefaultThinkingOptionID != "high" || len(models[2].ThinkingOptions) != 0 {
				t.Fatalf("daemon model picker = %+v", models)
			}
			srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": map[string]any{"Saved": map[string]any{"provider": provider, "model": "claude-opus-5-5-low"}}})
			rec := createTestAgent(t, srv, map[string]any{"requestId": "profile", "agentProfile": "Saved", "config": map[string]any{"cwd": cwd}})
			requireACPStoredSelection(t, srv, rec.ID, "claude-opus-5-5", "low")
		})
	}
}

func TestACPSelectorDaemonLaunchAndLiveControls(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			srv := acpSelectorServer(t, provider, "ok")
			rec := createTestAgent(t, srv, map[string]any{"requestId": "direct", "config": map[string]any{"provider": provider, "cwd": t.TempDir(), "model": "claude-opus-5-5-low"}})
			requireACPStoredSelection(t, srv, rec.ID, "claude-opus-5-5", "low")
			for _, tc := range []struct{ requested, model, thinking string }{
				{"gemini-4-carbon", "gemini-4-carbon", "high"},
				{"gemini-pro-orchestrator-neon", "gemini-pro-orchestrator-neon", ""},
				{"custom-high", "custom-high", "medium"},
				{"claude-opus-5-5-low", "claude-opus-5-5", "low"},
			} {
				sink := &recordingSink{}
				srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "requestId": "live", "modelId": tc.requested}))
				if payload := responsePayload(t, sink); payload["accepted"] != true {
					t.Fatalf("model response = %+v", payload)
				}
				requireACPStoredSelection(t, srv, rec.ID, tc.model, tc.thinking)
			}
			sink := &recordingSink{}
			srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "requestId": "bundle", "config": map[string]any{"modelId": "gemini-4-carbon", "thinkingOptionId": "low"}}))
			if payload := responsePayload(t, sink); payload["accepted"] != true {
				t.Fatalf("bundle response = %+v", payload)
			}
			requireACPStoredSelection(t, srv, rec.ID, "gemini-4-carbon", "low")
		})
	}
}

func TestACPSelectorDaemonRejectedControlsKeepSelection(t *testing.T) {
	for _, failure := range []string{"reject", "unacknowledged", "unchanged"} {
		t.Run(failure, func(t *testing.T) {
			srv := acpSelectorServer(t, "antigravity", failure)
			rec := createTestAgent(t, srv, map[string]any{"requestId": "direct", "config": map[string]any{"provider": "antigravity", "cwd": t.TempDir(), "model": "gemini-4-neon", "thinkingOptionId": "high"}})
			sink := &recordingSink{}
			srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "modelId": "gemini-4-carbon"}))
			if payload := responsePayload(t, sink); payload["accepted"] != false {
				t.Fatalf("rejected model response = %+v", payload)
			}
			requireACPStoredSelection(t, srv, rec.ID, "gemini-4-neon", "high")
			sink = &recordingSink{}
			srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "config": map[string]any{"modelId": "gemini-4-carbon", "thinkingOptionId": "low"}}))
			if payload := responsePayload(t, sink); payload["accepted"] != false {
				t.Fatalf("rejected bundle response = %+v", payload)
			}
			requireACPStoredSelection(t, srv, rec.ID, "gemini-4-neon", "high")
			mp, err := srv.startOrGetPiAgent(rec)
			if err != nil {
				t.Fatal(err)
			}
			state, err := mp.session.GetState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if state.Model.ID != "gemini-4-neon" || state.ThinkingLevel != "high" {
				t.Fatalf("failed bundle changed previous model's native selection: %+v", state)
			}
			sink = &recordingSink{}
			srv.handleSetAgentThinking(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "thinkingOptionId": "max"}))
			if payload := responsePayload(t, sink); payload["accepted"] != false {
				t.Fatalf("unsupported thinking response = %+v", payload)
			}
			requireACPStoredSelection(t, srv, rec.ID, "gemini-4-neon", "high")
		})
	}
}

func requireACPStoredSelection(t *testing.T, srv *Server, agentID, model, thinking string) store.AgentRecord {
	t.Helper()
	rec, err := srv.store.GetAgent(agentID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Config == nil || rec.Config.Model == nil || *rec.Config.Model != model {
		t.Fatalf("saved model = %+v; want %s", rec.Config, model)
	}
	gotThinking := ""
	if rec.Config.ThinkingOptionID != nil {
		gotThinking = *rec.Config.ThinkingOptionID
	}
	if gotThinking != thinking {
		t.Fatalf("saved thinking = %q; want %q", gotThinking, thinking)
	}
	return *rec
}
