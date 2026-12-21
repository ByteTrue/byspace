package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Claude only announces a session after the first prompt. The startup state is empty,
// so even a rejected first turn needs a persistence sync before the server shuts down.
type gatewayFailureSession struct {
	*idleStubSession
	state sdk.SessionState
}

func (s *gatewayFailureSession) GetState(context.Context) (*sdk.SessionState, error) {
	state := s.state
	return &state, nil
}

func TestClaudeFirstFailureSurvivesColdLoad(t *testing.T) {
	home := t.TempDir()
	const id = "agt_gateway_failure"
	const nativeID = "232d675c-73da-447b-812e-456e1f2a8235"
	cwd := t.TempDir()
	transcript := filepath.Join(cwd, nativeID+".jsonl")
	if err := os.WriteFile(transcript, []byte(`{"type":"user","message":{"content":"hello"}}
{"type":"assistant","error":"model_not_found","message":{"model":"<synthetic>","content":[{"type":"text","text":"Model not found"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("first turn", func(t *testing.T) {
		srv := newIsolatedTestServer(t, home)
		rec := coldAgent(t, srv, id, "claude")
		rec.Cwd = cwd
		session := &gatewayFailureSession{idleStubSession: &idleStubSession{}}
		srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
		if _, err := srv.startOrGetPiAgent(rec); err != nil {
			t.Fatal(err)
		}
		srv.agentPersistence.Wait()
		session.state = sdk.SessionState{SessionID: nativeID, SessionFile: transcript}
		session.emit(map[string]any{"type": "byspace_turn_failed", "error": "Model not found"})
		if items := session.appendedItems(); len(items) != 1 || items[0].Text != "[System Error] Model not found" {
			t.Fatalf("live failure: %+v", items)
		}
	})
	srv := newIsolatedTestServer(t, home)
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		path := providers.FindClaudeTranscript(cfg.SessionHandle, cfg.Cwd, cwd)
		if path != transcript {
			t.Fatalf("cold handle %q did not reopen the failed conversation", cfg.SessionHandle)
		}
		rows, err := providers.LoadClaudeTimelineFromJSONL(path)
		return &idleStubSession{timeline: rows}, err
	}
	history, err := srv.historyForRead(id)
	if err != nil || history.record.LastStatus != "error" || len(history.rows) != 2 || history.rows[1].Item.Text != "[System Error] Model not found" {
		t.Fatalf("cold failure: %+v, %v", history, err)
	}
}

type gatewayModelSession struct {
	*idleStubSession
	selected string
}

func (s *gatewayModelSession) SetModel(_ context.Context, provider, id string) (*sdk.Model, error) {
	s.selected = id
	return &sdk.Model{Provider: provider, ID: id}, nil
}

type codexFeatureGatewaySession struct {
	*gatewayModelSession
	features map[string]any
}

func (s *codexFeatureGatewaySession) SetFeatureValues(values map[string]any) {
	s.features = values
}

func TestCodexModelSwitchClearsPersistedServiceTierFromBundle(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := coldAgent(t, srv, "agent_codex_bundle_tier", "codex")
	oldModel := "gpt-5.3-codex"
	rec.Config = &store.AgentConfig{Model: &oldModel, FeatureValues: map[string]any{"service_tier": "flex"}}
	sess := &codexFeatureGatewaySession{gatewayModelSession: &gatewayModelSession{idleStubSession: &idleStubSession{}}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return sess, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
		"agentId": rec.ID, "requestId": "bundle-switch",
		"config": map[string]any{"modelId": "gpt-5.2", "featureValues": map[string]any{"service_tier": "flex", "plan_mode": true}},
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != true {
		t.Fatalf("response = %+v", payload)
	}
	updated, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := updated.Config.FeatureValues["service_tier"]; exists {
		t.Fatalf("persisted stale tier: %+v", updated.Config.FeatureValues)
	}
	if updated.Config.FeatureValues["plan_mode"] != true {
		t.Fatalf("unrelated feature lost: %+v", updated.Config.FeatureValues)
	}
}

func TestCodexModelSwitchClearsPersistedServiceTier(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := coldAgent(t, srv, "agent_codex_tier", "codex")
	oldModel := "gpt-5.3-codex"
	rec.Config = &store.AgentConfig{
		Model:         &oldModel,
		FeatureValues: map[string]any{"service_tier": "flex", "plan_mode": true},
	}
	sess := &gatewayModelSession{idleStubSession: &idleStubSession{}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return sess, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": rec.ID, "requestId": "switch", "modelId": "gpt-5.2",
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != true {
		t.Fatalf("response = %+v", payload)
	}
	updated, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := updated.Config.FeatureValues["service_tier"]; exists {
		t.Fatalf("persisted stale tier: %+v", updated.Config.FeatureValues)
	}
	if updated.Config.FeatureValues["plan_mode"] != true {
		t.Fatalf("unrelated feature lost: %+v", updated.Config.FeatureValues)
	}
}

func TestClaudeGatewayModelRoundTrip(t *testing.T) {
	for _, provider := range []string{"claude", "my-claude"} {
		t.Run(provider, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			if provider != "claude" {
				srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{provider: map[string]any{"extends": "claude"}}})
			}
			rec := coldAgent(t, srv, "agent_gateway", provider)
			model := "deepseek/deepseek-flash[1m]"
			rec.Config = &store.AgentConfig{Model: &model}
			sess := &gatewayModelSession{idleStubSession: &idleStubSession{}}
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if cfg.Model != model {
					t.Errorf("launch --model = %q, want %q", cfg.Model, model)
				}
				return sess, nil
			}
			if _, err := srv.startOrGetPiAgent(rec); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				id     string
				bundle bool
			}{{"z-ai/glm-5.3-flash[1m]", false}, {"Qwen/Qwen3.8-Flash-Next", true}} {
				sink := &recordingSink{}
				req := map[string]any{"agentId": rec.ID, "requestId": "select"}
				if tc.bundle {
					req["config"] = map[string]any{"modelId": tc.id}
					srv.handleAgentConfigApply(t.Context(), sink, request(t, req))
				} else {
					req["modelId"] = tc.id
					srv.handleSetAgentModel(t.Context(), sink, request(t, req))
				}
				if p := responsePayload(t, sink); p["accepted"] != true || sess.selected != tc.id {
					t.Errorf("bundle=%t selected %q, want %q, response=%v", tc.bundle, sess.selected, tc.id, p)
				}
			}
		})
	}
}

func TestProviderFeatureUpdateFromSessionPersistsNegotiatedValue(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := coldAgent(t, srv, "agent_copilot_feature_sync", "copilot")
	session := &idleStubSession{}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}
	session.mu.Lock()
	subs := append([]func(map[string]any){}, session.subs...)
	session.mu.Unlock()
	if len(subs) == 0 {
		t.Fatal("session did not subscribe to provider events")
	}
	subs[0](map[string]any{"type": "feature_values_changed", "featureValues": map[string]any{"agent": ""}})
	updated, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Config == nil || updated.Config.FeatureValues["agent"] != "" {
		t.Fatalf("provider feature selection was not persisted: %+v", updated.Config)
	}
}

type negotiatedFeatureSession struct {
	*idleStubSession
	features []providers.FeatureDefinition
}

func (s *negotiatedFeatureSession) FeatureDefinitions() []providers.FeatureDefinition {
	return s.features
}

func TestAgentSnapshotUsesNegotiatedProviderFeatureDefinitions(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := coldAgent(t, srv, "agent_configured_acp_features", "configured-acp")
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{
		"configured-acp": map[string]any{"extends": "acp", "label": "Configured ACP", "command": []any{"/bin/sh"}},
	}})
	session := &negotiatedFeatureSession{
		idleStubSession: &idleStubSession{},
		features:        []providers.FeatureDefinition{{ID: "custom_option", Label: "Custom option", Kind: "select", DefaultValue: "accepted"}},
	}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}
	payload := srv.buildAgentSnapshotPayload(rec)
	features, _ := payload["features"].([]providers.FeatureDefinition)
	if len(features) != 1 || features[0].ID != "custom_option" || features[0].DefaultValue != "accepted" {
		t.Fatalf("snapshot features = %+v", features)
	}
}
