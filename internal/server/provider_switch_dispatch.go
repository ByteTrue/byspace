package server

import (
	"context"
	"errors"
	"log/slog"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// The durable pending bit crosses launch/reload, not dispatch. Only a correlated
// native execution signal consumes it; a rejected attempt remains retryable.
func (s *Server) promptSession(ctx context.Context, mp *managedPi, prompt string, images []sdk.ImageContent) error {
	if mp == nil || mp.session == nil {
		return errors.New("agent session is unavailable")
	}
	rec := mp.recordSnapshot()
	if rec.ProviderHistory == nil || !rec.ProviderHistory.ContextPending {
		return s.promptSessionWithChief(ctx, mp, prompt, images)
	}
	pending := &chiefTurnConfirmation{}
	s.mu.Lock()
	mp.handoffPending = pending
	s.mu.Unlock()
	err := s.promptSessionWithChief(sdk.WithChatHistory(ctx, rec.ProviderHistory.Context), mp, prompt, images)
	if err != nil {
		s.mu.Lock()
		if mp.handoffPending == pending {
			mp.handoffPending = nil
		}
		s.mu.Unlock()
	}
	return err
}

func (s *Server) observeHandoffAdmission(mp *managedPi, session providers.ManagedSession, eventType string, event map[string]any) {
	started := providerConfirmedTurnStart(session, eventType, event)
	turnID, _ := event["turnId"].(string)
	s.mu.Lock()
	defer s.mu.Unlock()
	pending := mp.handoffPending
	if pending == nil || s.agents[mp.recordSnapshot().ID] != mp || mp.closing.Load() {
		return
	}
	if !started {
		if eventType == "byspace_turn_started" || eventType == "turn_start" {
			if pending.turnID == "" {
				pending.turnID = turnID
			}
		}
		return
	}
	if pending.turnID != "" && turnID != "" && pending.turnID != turnID {
		return
	}
	rec := mp.mutateRecord(func(rec *store.AgentRecord) { rec.ProviderHistory.ContextPending = false })
	if err := s.store.UpsertAgent(rec); err != nil {
		// Keep it consumed in this runtime even if storage fails: native admission
		// must not duplicate context on a subsequent prompt.
		slog.Warn("save handoff admission", "agentId", rec.ID, "error", err)
		return
	}
	mp.handoffPending = nil
}
