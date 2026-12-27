package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

type controlledFeatureSession struct {
	*idleStubSession
	features []providers.FeatureDefinition
}

func (s *controlledFeatureSession) FeatureDefinitions() []providers.FeatureDefinition {
	return s.features
}

func (s *controlledFeatureSession) ModeDefinitions() []providers.ModeDefinition {
	return nil
}

func TestAgentSnapshotFeatureInventoryContract(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()

	attach := func(id string, features []providers.FeatureDefinition) store.AgentRecord {
		rec := store.AgentRecord{ID: id, Provider: "pi", Cwd: cwd, LastStatus: "idle", Labels: map[string]string{}}
		session := &controlledFeatureSession{idleStubSession: &idleStubSession{}, features: features}
		srv.mu.Lock()
		srv.agents[id] = &managedAgent{session: session}
		srv.mu.Unlock()
		return rec
	}

	nilPayload := srv.buildAgentSnapshotPayload(attach("agt_nil_features", nil))
	if _, present := nilPayload["features"]; present {
		t.Fatalf("nil feature inventory serialized as %#v", nilPayload["features"])
	}
	if encoded, err := json.Marshal(nilPayload); err != nil || strings.Contains(string(encoded), `"features":null`) {
		t.Fatalf("nil feature snapshot = %s, err=%v", encoded, err)
	}

	emptyPayload := srv.buildAgentSnapshotPayload(attach("agt_empty_features", []providers.FeatureDefinition{}))
	rawEmpty, present := emptyPayload["features"].([]providers.FeatureDefinition)
	if !present || rawEmpty == nil || len(rawEmpty) != 0 {
		t.Fatalf("explicit empty feature inventory = %#v (present=%t)", emptyPayload["features"], present)
	}
	if modes, ok := emptyPayload["availableModes"].([]providers.ModeDefinition); !ok || modes == nil || len(modes) != 0 {
		t.Fatalf("nil session modes serialized as %#v", emptyPayload["availableModes"])
	}

	for _, provider := range []string{"pi", "opencode", "custom-featureless"} {
		rec := store.AgentRecord{ID: "agt_" + provider, Provider: provider, Cwd: cwd, LastStatus: "idle", Labels: map[string]string{}}
		payload := srv.buildAgentSnapshotPayload(rec)
		features, ok := payload["features"].([]providers.FeatureDefinition)
		if !ok || features == nil || len(features) != 0 {
			t.Fatalf("%s features = %#v", provider, payload["features"])
		}
		if encoded, err := json.Marshal(payload); err != nil || strings.Contains(string(encoded), `"features":null`) {
			t.Fatalf("%s snapshot = %s, err=%v", provider, encoded, err)
		}
	}
}

func TestProviderFeaturesWireOmitsNilAndKeepsOptionError(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()

	for _, provider := range []string{"pi", "opencode"} {
		sink := &recordingSink{}
		srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
			"type": "provider.features.list.request", "requestId": "features-" + provider,
			"provider": provider, "draftConfig": map[string]any{"provider": provider, "cwd": cwd},
		}))
		response := responsePayload(t, sink)
		if response["error"] != nil {
			t.Fatalf("%s features error = %#v", provider, response["error"])
		}
		features, ok := response["features"].([]any)
		if !ok || features == nil || len(features) != 0 {
			t.Fatalf("%s features = %#v", provider, response["features"])
		}
		if strings.Contains(sink.texts[0], `"features":null`) {
			t.Fatalf("%s features frame serialized null: %s", provider, sink.texts[0])
		}
	}

	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
		"type": "provider.features.list.request", "requestId": "features-rejected",
		"provider": "pi",
		"draftConfig": map[string]any{
			"provider": "pi", "cwd": cwd,
			"providerOptions": map[string]any{"command": "not-host-owned"},
		},
	}))
	response := responsePayload(t, sink)
	if _, present := response["features"]; present {
		t.Fatalf("option-rejection features should be omitted, got %#v", response["features"])
	}
	errorText, ok := response["error"].(string)
	if !ok || !strings.Contains(errorText, `option "command" is owned by the host`) {
		t.Fatalf("option-rejection error = %#v", response["error"])
	}
	if strings.Contains(sink.texts[0], `"features":null`) {
		t.Fatalf("option-rejection frame serialized null features: %s", sink.texts[0])
	}
}

func TestAgentSnapshotWireOmitsNilFeatureInventory(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "agt_wire_nil_features", Provider: "pi", Cwd: t.TempDir(), LastStatus: "idle", Labels: map[string]string{}}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedAgent{session: &controlledFeatureSession{idleStubSession: &idleStubSession{}, features: nil}}
	srv.mu.Unlock()

	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
		"type": "agent.list.request", "requestId": "agents-featureless",
	}))
	if strings.Contains(sink.texts[0], `"features":null`) {
		t.Fatalf("fetch_agents frame serialized null features: %s", sink.texts[0])
	}
	response := responsePayload(t, sink)
	entries, ok := response["entries"].([]any)
	if !ok {
		t.Fatalf("fetch_agents entries = %#v", response["entries"])
	}
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		agent, _ := entry["agent"].(map[string]any)
		if agent["id"] != rec.ID {
			continue
		}
		if _, present := agent["features"]; present {
			t.Fatalf("nil feature inventory reached fetch_agents payload: %#v", agent["features"])
		}
		return
	}
	t.Fatalf("featureless agent missing from fetch_agents response: %#v", response)
}
