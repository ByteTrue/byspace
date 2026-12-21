package server

import (
	"context"
	"log/slog"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func acpSelectionState(ctx context.Context, session providers.ManagedSession) (*sdk.SessionState, error) {
	if _, ok := session.(*providers.ACPSession); !ok {
		return nil, nil
	}
	return session.GetState(ctx)
}

// ACP model switches can also change or remove thinking. Persist the negotiated pair,
// not the draft or a legacy compound ID, so the next launch and other clients agree.
func applyACPSelection(rec *store.AgentRecord, state *sdk.SessionState) {
	if state == nil {
		return
	}
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	rec.Config.Model = nil
	if state.Model != nil {
		rec.Config.Model = &state.Model.ID
	}
	rec.Config.ThinkingOptionID = &state.ThinkingLevel
	if rec.RuntimeInfo == nil {
		rec.RuntimeInfo = &store.AgentRuntimeInfo{Provider: rec.Provider}
	}
	rec.RuntimeInfo.SessionID = &state.SessionID
	rec.RuntimeInfo.Model = rec.Config.Model
	rec.RuntimeInfo.ThinkingOptionID = &state.ThinkingLevel
}

// A failed multi-step selection can still change native state. Keep that confirmed
// state for controls and the next launch without persisting any rejected request.
func (s *Server) syncACPSelection(ctx context.Context, mp *managedPi) {
	state, err := acpSelectionState(ctx, mp.session)
	if err != nil || state == nil {
		return
	}
	s.mu.Lock()
	rec := mp.mutateRecord(func(rec *store.AgentRecord) {
		applyACPSelection(rec, state)
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	})
	s.mu.Unlock()
	if err := s.store.UpsertAgent(rec); err != nil {
		slog.Error("persist confirmed ACP selection", "agentId", rec.ID, "error", err)
	}
	s.broadcastAgentUpdate(rec)
}

func requiresLiveSelectionAcceptance(mp *managedPi) bool {
	_, acp := mp.session.(*providers.ACPSession)
	return acp || mp.recordSnapshot().Provider == "muse"
}
