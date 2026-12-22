package server

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type nativeOptionSession struct {
	*idleStubSession
	err   error
	patch map[string]any
}

func (s *nativeOptionSession) ApplyOptions(_ context.Context, patch map[string]any) error {
	s.patch = patch
	return s.err
}

func TestNativeOptionControlAppliesOnlyExplicitAutoAccept(t *testing.T) {
	for _, reject := range []bool{false, true} {
		for _, bundle := range []bool{false, true} {
			t.Run(testBoolName(reject)+"/"+testBoolName(bundle), func(t *testing.T) {
				srv := newIsolatedTestServer(t, t.TempDir())
				if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"opencode": map[string]any{"enabled": true}}}); err != nil {
					t.Fatal(err)
				}
				rec := coldAgent(t, srv, "agt_options", "opencode")
				rec.Config = &store.AgentConfig{FeatureValues: map[string]any{"auto_accept": false, "unrelated": "keep"}, ProviderOptions: map[string]any{"permission": "deny"}}
				session := &nativeOptionSession{idleStubSession: &idleStubSession{}}
				if reject {
					session.err = errors.New("native option refused")
				}
				srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
				if _, err := srv.startOrGetPiAgent(rec); err != nil {
					t.Fatal(err)
				}
				if err := srv.store.UpsertAgent(rec); err != nil {
					t.Fatal(err)
				}
				srv.agentPersistence.Wait()
				sink := &recordingSink{}
				if bundle {
					srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "config": map[string]any{"featureValues": map[string]any{"auto_accept": true}}}))
				} else {
					srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", request(t, map[string]any{"agentId": rec.ID, "featureId": "auto_accept", "value": true}))
				}
				if responsePayload(t, sink)["accepted"] != !reject {
					t.Fatal(responsePayload(t, sink))
				}
				if !reflect.DeepEqual(session.patch, map[string]any{"auto_accept": true}) {
					t.Fatalf("native patch=%v", session.patch)
				}
				saved, err := store.New(srv.homeDir).GetAgent(rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				if saved.Config.FeatureValues["auto_accept"] != !reject || saved.Config.FeatureValues["unrelated"] != "keep" || saved.Config.ProviderOptions["permission"] != "deny" {
					t.Fatalf("saved config=%+v", saved.Config)
				}
			})
		}
	}
}

func TestNativeOptionControlRejectsPermissionRuleChanges(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"opencode": map[string]any{"enabled": true}}}); err != nil {
		t.Fatal(err)
	}
	rec := coldAgent(t, srv, "agt_option_rules", "opencode")
	rec.Config = &store.AgentConfig{ProviderOptions: map[string]any{"permission": "deny"}}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := &nativeOptionSession{idleStubSession: &idleStubSession{}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return session, nil }
	if _, err := srv.startOrGetPiAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.agentPersistence.Wait()
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{
		"agentId": rec.ID, "config": map[string]any{"featureValues": map[string]any{"auto_accept": true, "permission": "allow"}},
	}))
	if responsePayload(t, sink)["accepted"] != false || session.patch != nil {
		t.Fatalf("permission rules reached native option setter: response=%v patch=%v", responsePayload(t, sink), session.patch)
	}
	saved, err := store.New(srv.homeDir).GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.ProviderOptions["permission"] != "deny" || saved.Config.FeatureValues["auto_accept"] != nil {
		t.Fatalf("rejected permission rules persisted: %+v", saved.Config)
	}
}

func testBoolName(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

// The server consumes native split IDs without letting a model switch retain a cleared variant.
type nativeSelectionSession struct{ *idleStubSession }

func (*nativeSelectionSession) SetModel(context.Context, string, string) (*sdk.Model, error) {
	return &sdk.Model{Provider: "fixture", ID: "default/model"}, nil
}
func (*nativeSelectionSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{SessionID: "native-controls", Model: &sdk.Model{Provider: "fixture", ID: "default/model"}, ThinkingLevel: ""}, nil
}

func TestNativeModelResetPersistsUnsetAndClearedVariant(t *testing.T) {
	for _, bundle := range []bool{false, true} {
		t.Run(testBoolName(bundle), func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"opencode": map[string]any{"enabled": true}}}); err != nil {
				t.Fatal(err)
			}
			rec := coldAgent(t, srv, "agt_reset", "opencode")
			model, thinking := "fixture/previous", "high"
			rec.Config = &store.AgentConfig{Model: &model, ThinkingOptionID: &thinking}
			rec.Persistence = &store.AgentPersistenceHandle{SessionID: "native-controls"}
			srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
				return &nativeSelectionSession{&idleStubSession{}}, nil
			}
			if _, err := srv.startOrGetPiAgent(rec); err != nil {
				t.Fatal(err)
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			if bundle {
				srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "config": map[string]any{"modelId": nil}}))
			} else {
				srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "modelId": nil}))
			}
			if responsePayload(t, sink)["accepted"] != true {
				t.Fatal(responsePayload(t, sink))
			}
			saved, err := store.New(srv.homeDir).GetAgent(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Config.Model != nil || saved.Config.ThinkingOptionID == nil || *saved.Config.ThinkingOptionID != "" {
				t.Fatalf("reset config=%+v", saved.Config)
			}
		})
	}
}
