package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	agenttitle "github.com/ByteTrue/byspace/internal/agent/title"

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
	if state.ModeID != "" {
		rec.Config.ModeID = &state.ModeID
		rec.RuntimeInfo.ModeID = &state.ModeID
	}
	applyACPSessionInfo(rec, state)
}

func applyACPSessionInfo(rec *store.AgentRecord, state *sdk.SessionState) {
	// Native naming may improve a provisional title, but never replaces a
	// manual title or the product's completed background naming decision.
	if title := agenttitle.ClampExplicit(state.SessionName); title != "" && !rec.ManualTitleSet && !rec.AutoTitleApplied {
		rec.Title = &title
	}
	if at, err := time.Parse(time.RFC3339Nano, state.LastActivityAt); err == nil {
		previous, _ := time.Parse(time.RFC3339Nano, rec.LastActivityAt)
		if at.After(previous) {
			rec.LastActivityAt = at.UTC().Format(time.RFC3339Nano)
		}
	}
}

func negotiateACPResumeOverrides(ctx context.Context, sess providers.ManagedSession, provider string, overrides map[string]any) (*sdk.SessionState, error) {
	session, ok := sess.(*providers.ACPSession)
	if !ok || len(overrides) == 0 {
		return nil, nil
	}
	if model, _ := overrides["model"].(string); strings.TrimSpace(model) != "" && model != "default" {
		if _, err := session.SetModel(ctx, provider, model); err != nil {
			return nil, err
		}
	}
	if mode, _ := overrides["modeId"].(string); strings.TrimSpace(mode) != "" && mode != "default" {
		if err := session.SetMode(ctx, mode); err != nil {
			return nil, err
		}
	}
	if thinking, _ := overrides["thinkingOptionId"].(string); strings.TrimSpace(thinking) != "" && thinking != "default" {
		if err := session.SetThinkingLevel(ctx, thinking); err != nil {
			return nil, err
		}
	}
	return session.GetState(ctx)
}

// A failed multi-step selection can still change native state. Keep that confirmed
// state for controls and the next launch without persisting any rejected request.
func (s *Server) syncACPSelection(ctx context.Context, mp *managedPi) {
	state, err := acpSelectionState(ctx, mp.session)
	if err != nil || state == nil || s.checkAgentControl(mp) != nil {
		return
	}
	rec, err := s.persistACPSelection(mp, state)
	if err != nil {
		slog.Error("persist confirmed ACP selection", "agentId", mp.recordSnapshot().ID, "error", err)
		return
	}
	s.broadcastAgentUpdate(rec)
}

func (s *Server) persistACPSelection(mp *managedPi, state *sdk.SessionState) (store.AgentRecord, error) {
	owner := mp.recordSnapshot()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	apply := func(rec *store.AgentRecord) {
		applyACPSelection(rec, state)
		rec.UpdatedAt = now
	}
	_, updated, err := s.store.UpdateAgent(owner.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != owner.Provider || rec.ArchivedAt != nil || !samePersistenceIdentity(rec.Persistence, owner.Persistence) {
			return false
		}
		apply(rec)
		return true
	})
	if err != nil {
		return store.AgentRecord{}, err
	}
	if !updated {
		return store.AgentRecord{}, errors.New("agent changed before saving selection")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agents[owner.ID] != mp || mp.closing.Load() {
		return store.AgentRecord{}, errors.New("agent session changed while saving selection")
	}
	return mp.mutateRecord(apply), nil
}
