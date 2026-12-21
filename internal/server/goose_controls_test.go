package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type rejectedGooseControlSession struct{ *idleStubSession }

func (*rejectedGooseControlSession) SetModel(context.Context, string, string) (*sdk.Model, error) {
	return nil, errors.New("Goose backend applied, but model was not confirmed")
}

func TestGooseRejectedModelDoesNotPersistRequestedConfiguration(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	for _, operation := range []string{"model", "profile"} {
		t.Run(operation, func(t *testing.T) {
			srv, err := New(Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			rec := coldAgent(t, srv, "agent_goose_controls", "goose")
			oldModel := "direct/shared"
			rec.Config = &store.AgentConfig{Model: &oldModel}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			session := &rejectedGooseControlSession{idleStubSession: &idleStubSession{}}
			srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
			if _, err := srv.startOrGetPiAgent(rec); err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			if operation == "model" {
				srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
					"agentId": rec.ID, "requestId": "goose-model", "modelId": "gateway/vendor/nested/model",
				}))
			} else {
				srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
					"agentId": rec.ID, "requestId": "goose-profile", "config": map[string]any{"modelId": "gateway/vendor/nested/model"},
				}))
			}
			if payload := responsePayload(t, sink); payload["accepted"] != false {
				t.Fatalf("response=%+v", payload)
			}
			updated, err := srv.store.GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if updated.Config == nil || updated.Config.Model == nil || *updated.Config.Model != oldModel {
				t.Fatalf("rejected model persisted: %+v", updated.Config)
			}
		})
	}
}
