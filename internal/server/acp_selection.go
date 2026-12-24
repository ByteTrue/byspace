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

func (s *Server) applyACPResumeOverrides(ctx context.Context, mp *managedPi, overrides map[string]any) error {
	session, ok := mp.session.(*providers.ACPSession)
	if !ok || len(overrides) == 0 {
		return nil
	}
	if model, _ := overrides["model"].(string); strings.TrimSpace(model) != "" && model != "default" {
		if _, err := session.SetModel(ctx, mp.recordSnapshot().Provider, model); err != nil {
			return err
		}
	}
	if mode, _ := overrides["modeId"].(string); strings.TrimSpace(mode) != "" && mode != "default" {
		if err := session.SetMode(ctx, mode); err != nil {
			return err
		}
	}
	if thinking, _ := overrides["thinkingOptionId"].(string); strings.TrimSpace(thinking) != "" && thinking != "default" {
		if err := session.SetThinkingLevel(ctx, thinking); err != nil {
			return err
		}
	}
	state, err := session.GetState(ctx)
	if err != nil {
		return err
	}
	candidate := mp.recordSnapshot()
	applyACPSelection(&candidate, state)
	provider := candidate.Provider
	saved, persisted, saveErr := s.store.UpdateAgent(candidate.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil {
		return saveErr
	}
	if !persisted || saved == nil {
		// A newly imported runtime is registered before its first record is written.
		s.mu.Lock()
		stillLive := s.agents[candidate.ID] == mp && !mp.closing.Load()
		s.mu.Unlock()
		if !stillLive {
			return errors.New("agent changed before saving selection")
		}
		candidateCopy := candidate.Clone()
		if err := s.store.UpsertAgent(candidateCopy); err != nil {
			return err
		}
		saved = &candidateCopy
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[candidate.ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return errors.New("agent session changed while saving selection")
	}
	mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	s.mu.Unlock()
	return nil
}

// A failed multi-step selection can still change native state. Keep that confirmed
// state for controls and the next launch without persisting any rejected request.
func (s *Server) syncACPSelection(ctx context.Context, mp *managedPi) {
	state, err := acpSelectionState(ctx, mp.session)
	if err != nil || state == nil {
		return
	}
	if err := s.checkAgentControl(mp); err != nil {
		return
	}
	candidate := mp.recordSnapshot()
	applyACPSelection(&candidate, state)
	candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	provider := candidate.Provider
	saved, persisted, saveErr := s.store.UpdateAgent(candidate.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil {
		slog.Error("persist confirmed ACP selection", "agentId", candidate.ID, "error", saveErr)
		return
	}
	if !persisted || saved == nil {
		return
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[candidate.ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return
	}
	rec := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	s.mu.Unlock()
	s.broadcastAgentUpdate(rec)
}
