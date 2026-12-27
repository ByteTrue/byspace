package server

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// Switching back to a provider may reuse its native handle. The new handoff
// is durable before the previous runtime has finished delivering callbacks.
func TestProviderEventRejectsReplacedSegment(t *testing.T) {
	for _, event := range []map[string]any{
		{"type": "feature_values_changed", "values": map[string]any{"auto_accept": true}},
		{"type": "mode_changed", "currentModeId": "default"},
		{"type": "agent_settled"},
		{"type": "process_exit"},
	} {
		t.Run(event["type"].(string), func(t *testing.T) {
			srv := newStubFactoryTestServer(t, "claude", "")
			rec := seedArchiveAgent(t, srv, store.AgentRecord{
				ID: "observed", Cwd: t.TempDir(), Provider: "claude", LastStatus: "running",
				ProviderHistory: &store.ProviderHistory{Context: "source", ContextPending: true, ContextAttemptID: "first"},
			})
			peer := &idleStubSession{}
			if _, err := srv.registerAgentSession(rec, peer); err != nil {
				t.Fatal(err)
			}
			replaceHandoffAttempt(t, srv, rec.ID)
			before, err := srv.store.GetAgent(rec.ID)
			if err != nil || before == nil {
				t.Fatalf("read new segment: %v", err)
			}
			observer := attachRecordingSink(srv)
			inbound := srv.openInboundSession(t.Context(), observer)
			defer inbound.cancelSession()
			inbound.handleTextFrame(subscribeFrame(t, "watch", []string{rec.ID}))
			observer.reset()
			peer.emit(event)
			after, err := srv.store.GetAgent(rec.ID)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Errorf("late event changed the replacement record: %+v %v", after, err)
			}
			if observer.count() != 0 {
				t.Errorf("late event published %v", sessionTypes(observer))
			}
		})
	}
}

type statusDuringTurnStart struct {
	idleStubSession
	onStatus func()
}

func (p *statusDuringTurnStart) Status() string {
	if start := p.onStatus; start != nil {
		p.onStatus = nil
		start()
		return "idle"
	}
	return "running"
}

func TestAgentSettledCannotOverwriteTurnStartedDuringStatus(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "turn-start", Cwd: t.TempDir()})
	peer := &statusDuringTurnStart{}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	peer.onStatus = func() { peer.emit(map[string]any{"type": "turn_start", "turnId": "next"}) }
	observer := attachRecordingSink(srv)
	peer.emit(map[string]any{"type": "agent_settled"})
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.LastStatus != "running" {
		t.Errorf("agent_settled overwrote the next turn: %+v %v", saved, err)
	}
	if updates := agentUpdateFrames(t, observer); len(updates) != 1 {
		t.Errorf("expected only the next turn's update, got %d", len(updates))
	}
}

type featureAcknowledgementSession struct {
	idleStubSession
	onRead func()
}

func (p *featureAcknowledgementSession) ApplyFeatureValues(context.Context, map[string]any) error {
	return nil
}

func (p *featureAcknowledgementSession) EffectiveFeatureValues() map[string]any {
	if read := p.onRead; read != nil {
		p.onRead = nil
		read()
	}
	return map[string]any{"auto_accept": true}
}

func (*featureAcknowledgementSession) FeaturePreferenceUpdates() map[string]any { return nil }

func TestFeatureAcknowledgementCannotChangeReplacedSegment(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "feature-ack", Cwd: t.TempDir(), ProviderHistory: &store.ProviderHistory{ContextPending: true, Context: "source"},
	})
	peer := &featureAcknowledgementSession{}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	peer.onRead = func() { replaceHandoffAttempt(t, srv, rec.ID) }
	observer := attachRecordingSink(srv)
	sink := &recordingSink{}
	srv.handleAgentParityOps(t.Context(), sink, "agent.feature.set.request", request(t, map[string]any{
		"agentId": rec.ID, "requestId": "feature", "featureId": "auto_accept", "value": true,
	}))
	payload := decodeLastSessionPayload(t, sink, "agent.feature.set.response")
	if payload["accepted"] != false || payload["error"] == nil {
		t.Errorf("acknowledged a setting on the wrong segment: %+v", payload)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ProviderHistory.ContextAttemptID != "replacement" || len(featureValuesOf(*saved)) != 0 || observer.count() != 0 {
		t.Errorf("feature acknowledgement overwrote a replacement: %+v %v frames=%v", saved, err, sessionTypes(observer))
	}
}

func TestScheduledPromptChecksOwnerBeforeStampAndAfterDispatch(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wantPrompts int
		wantFailure bool
	}{
		{"stamp", 0, true},
		{"dispatch", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newFactoryTestServer(t, t.TempDir())
			rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "scheduled", Cwd: t.TempDir()})
			peer := &idleStubSession{}
			mp, err := srv.registerAgentSession(rec, peer)
			if err != nil {
				t.Fatal(err)
			}
			replace := func() {
				rec.ProviderHistory = &store.ProviderHistory{Context: "replacement"}
				rec.LastStatus = "closed"
				if err := srv.store.UpsertAgent(rec); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "stamp" {
				replace()
			} else {
				peer.promptHook = replace
			}
			_, err = srv.runScheduledTurn(t.Context(), mp, "scheduled prompt")
			if (err != nil) != tc.wantFailure || len(peer.promptedTexts()) != tc.wantPrompts {
				t.Errorf("scheduled prompts=%v error=%v, want %d prompts, failure=%t", peer.promptedTexts(), err, tc.wantPrompts, tc.wantFailure)
			}
			saved, err := srv.store.GetAgent(rec.ID)
			if err != nil || saved == nil || saved.LastStatus != "closed" || saved.LastUserMessageAt != nil || saved.UpdatedAt != rec.UpdatedAt {
				t.Errorf("scheduled prompt overwrote the replacement: %+v %v", saved, err)
			}
		})
	}
}

func TestChiefTelegramPromptDoesNotStampReplacedSession(t *testing.T) {
	bridge, peer, msg, platform := newChiefCommandFixture(t)
	rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || rec == nil {
		t.Fatalf("resolve session: %v", err)
	}
	rec.ProviderHistory = &store.ProviderHistory{Context: "replacement"}
	if err := bridge.hostServer(t).store.UpsertAgent(*rec); err != nil {
		t.Fatal(err)
	}
	msg.Content = "do not dispatch"
	bridge.handleTelegramPrompt(platform, msg)
	if len(peer.prompts) != 0 || !strings.Contains(platform.lastReply(), "Prompt failed") || bridge.hasActiveStream(rec.ID) {
		t.Errorf("stale Telegram prompt: prompts=%v reply=%q", peer.prompts, platform.lastReply())
	}
	saved, err := bridge.hostServer(t).store.GetAgent(rec.ID)
	if err != nil || saved == nil || !reflect.DeepEqual(saved.LastUserMessageAt, rec.LastUserMessageAt) || saved.UpdatedAt != rec.UpdatedAt {
		t.Errorf("Telegram prompt stamped a replacement: %+v %v", saved, err)
	}
}

func replaceHandoffAttempt(t *testing.T, srv *Server, id string) {
	t.Helper()
	_, changed, err := srv.store.UpdateAgent(id, func(current *store.AgentRecord) bool {
		current.ProviderHistory.ContextAttemptID = "replacement"
		return true
	})
	if err != nil || !changed {
		t.Fatalf("replace handoff attempt: %v", err)
	}
}
