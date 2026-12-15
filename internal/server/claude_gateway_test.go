package server

import (
	"context"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type gatewayModelSession struct {
	*idleStubSession
	selected string
}

func (s *gatewayModelSession) SetModel(_ context.Context, provider, id string) (*sdk.Model, error) {
	s.selected = id
	return &sdk.Model{Provider: provider, ID: id}, nil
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
