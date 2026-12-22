package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type rejectedMuseControlSession struct{ *idleStubSession }

func (*rejectedMuseControlSession) SetModel(context.Context, string, string) (*sdk.Model, error) {
	return nil, errors.New("Muse rejected model")
}
func (*rejectedMuseControlSession) SetThinkingLevel(context.Context, string) error {
	return errors.New("Muse rejected thinking")
}
func (*rejectedMuseControlSession) SetMode(context.Context, string) error {
	return errors.New("Muse rejected mode")
}

func TestMuseRejectedControlDoesNotPersistTheDraft(t *testing.T) {
	srv := newStubFactoryTestServer(t, "muse", "")
	rec := coldAgent(t, srv, "agent_muse_controls", "muse")
	oldModel := "meta/old"
	rec.Config = &store.AgentConfig{Model: &oldModel}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := &rejectedMuseControlSession{idleStubSession: &idleStubSession{}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{
		"agentId": rec.ID, "requestId": "muse-model", "modelId": "meta/new",
	}))
	if payload := responsePayload(t, sink); payload["accepted"] != false {
		t.Fatalf("response=%+v", payload)
	}
	updated, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Config == nil || updated.Config.Model == nil || *updated.Config.Model != oldModel {
		t.Fatalf("model persisted after rejection: %+v", updated.Config)
	}
}
