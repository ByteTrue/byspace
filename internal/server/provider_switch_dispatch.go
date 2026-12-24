package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

var errHandoffUncertain = errors.New("previous provider handoff delivery is uncertain; review the native conversation before continuing")

// A provider name alone cannot identify the recipient: the same provider can
// have a different native session before a late prompt or callback arrives.
func sameHandoffTarget(current *store.AgentRecord, owner store.AgentRecord) bool {
	return current.ArchivedAt == nil && current.Provider == owner.Provider &&
		samePersistenceIdentity(current.Persistence, owner.Persistence) &&
		current.ProviderHistory != nil && owner.ProviderHistory != nil &&
		current.ProviderHistory.Context == owner.ProviderHistory.Context &&
		current.ProviderHistory.ContextPending == owner.ProviderHistory.ContextPending &&
		current.ProviderHistory.ContextAttemptID == owner.ProviderHistory.ContextAttemptID
}

// Journal the attempt before transmission. Native user rows are not admission
// receipts: some adapters record them before rejecting a prompt. If the outcome
// cannot be saved, restoration must refuse rather than guess and re-inject.
func (s *Server) promptSession(ctx context.Context, mp *managedPi, prompt string, images []sdk.ImageContent, messageID string) (err error) {
	if mp == nil || mp.session == nil {
		return errors.New("agent session is unavailable")
	}
	previous, _ := mp.turns.lookup("")
	defer func() {
		if err == nil {
			// Own the accepted turn before the caller releases prompt admission;
			// the provider can fail before its turn_started event arrives.
			mp.bindPrompt(previous.id, messageID)
		}
	}()
	rec := mp.recordSnapshot()
	if rec.ProviderHistory == nil || !rec.ProviderHistory.ContextPending {
		return s.promptSessionWithChief(ctx, mp, prompt, images)
	}
	s.mu.Lock()
	rec = mp.recordSnapshot()
	if s.agents[rec.ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return errors.New("agent runtime changed before handoff")
	}
	if rec.ProviderHistory == nil || !rec.ProviderHistory.ContextPending {
		s.mu.Unlock()
		return s.promptSessionWithChief(ctx, mp, prompt, images)
	}
	if rec.ProviderHistory.ContextAttemptID != "" || mp.handoffPending != nil || mp.handoffInFlight {
		s.mu.Unlock()
		return errHandoffUncertain
	}
	pending := &chiefTurnConfirmation{token: newMessageID()}
	// Reserve dispatch admission before releasing the lock; the durable attempt
	// marker is written outside Server.mu and rolled back on failure.
	mp.handoffInFlight = true
	ownerID := rec.ID
	contextHistory := rec.ProviderHistory.Context
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		mp.handoffInFlight = false
		s.mu.Unlock()
	}()
	_, updated, err := s.store.UpdateAgent(ownerID, func(current *store.AgentRecord) bool {
		if !sameHandoffTarget(current, rec) {
			return false
		}
		current.ProviderHistory.ContextAttemptID = pending.token
		return true
	})
	if err != nil {
		return fmt.Errorf("save handoff attempt before dispatch: %w", err)
	}
	if !updated {
		return errors.New("save handoff attempt before dispatch: handoff record changed or is no longer live")
	}
	s.mu.Lock()
	if s.agents[ownerID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return errors.New("agent runtime changed before handoff")
	}
	live := mp.recordSnapshot()
	if !sameHandoffTarget(&live, rec) {
		s.mu.Unlock()
		return errHandoffUncertain
	}
	mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.ProviderHistory.ContextAttemptID = pending.token
	})
	mp.handoffPending = pending
	s.mu.Unlock()
	err = s.promptSessionWithChief(sdk.WithChatHistory(ctx, contextHistory), mp, prompt, images)
	if providers.IsNativePromptRejection(err) {
		saveErr := s.finishHandoffAttempt(mp, pending, false)
		return errors.Join(err, saveErr)
	}
	return err
}

func (s *Server) observeHandoffAdmission(mp *managedPi, session providers.ManagedSession, eventType string, event map[string]any) {
	started := providerConfirmedTurnStart(session, eventType, event)
	turnID, _ := event["turnId"].(string)
	s.mu.Lock()
	pending := mp.handoffPending
	if pending == nil || s.agents[mp.recordSnapshot().ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return
	}
	if !started && (eventType == "byspace_turn_started" || eventType == "turn_start") {
		if pending.turnID == "" {
			pending.turnID = turnID
		}
		s.mu.Unlock()
		return
	}
	if pending.turnID != "" && turnID != "" && pending.turnID != turnID {
		s.mu.Unlock()
		return
	}
	rejected := eventType == "byspace_turn_failed" && event["admissionRejected"] == true
	if !started && !rejected {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if err := s.finishHandoffAttempt(mp, pending, started); err != nil {
		slog.Warn("save handoff outcome", "agentId", mp.recordSnapshot().ID, "error", err)
	}
}

// A native rejection is observable even when storage fails. Re-announce only
// the already-journaled attempt, never a new error state, attention or retry.
// A refused update (deleted or retired owner) is not a storage failure.
func (s *Server) reportUncertainHandoffRejection(mp *managedPi, event map[string]any, timestamp string, timelineEndSeq int) {
	if event["admissionRejected"] != true {
		return
	}
	turnID := eventString(event, "turnId")
	s.mu.Lock()
	rec, pending := mp.recordSnapshot(), mp.handoffPending
	current := s.agents[rec.ID] == mp && !mp.closing.Load() && pending != nil &&
		(pending.turnID == "" || pending.turnID == turnID) && handoffRecordUncertain(rec) &&
		rec.ProviderHistory.ContextAttemptID == pending.token
	s.mu.Unlock()
	if !current {
		return
	}
	s.broadcastTurnFailure(rec, timelineEndSeq, turnID, timestamp, formatTurnFailedMessage(event))
	s.broadcastAgentUpdate(rec)
}

// Persist the handoff outcome before advancing the live runtime. A failed write
// leaves the attempt pending so the caller can retry or resolve it explicitly.
func (s *Server) finishHandoffAttempt(mp *managedPi, pending *chiefTurnConfirmation, admitted bool) error {
	s.mu.Lock()
	rec := mp.recordSnapshot()
	eligible := s.agents[rec.ID] == mp && !mp.closing.Load() && mp.handoffPending == pending &&
		rec.ProviderHistory != nil && rec.ProviderHistory.ContextPending &&
		rec.ProviderHistory.ContextAttemptID == pending.token
	ownerID := rec.ID
	s.mu.Unlock()
	if !eligible {
		return nil
	}
	_, updated, err := s.store.UpdateAgent(ownerID, func(current *store.AgentRecord) bool {
		if !sameHandoffTarget(current, rec) {
			return false
		}
		if admitted {
			current.ProviderHistory.ContextPending = false
		}
		current.ProviderHistory.ContextAttemptID = ""
		return true
	})
	if err != nil || !updated {
		return err
	}
	s.mu.Lock()
	if s.agents[ownerID] == mp && !mp.closing.Load() && mp.handoffPending == pending {
		mp.mutateRecord(func(rec *store.AgentRecord) {
			if rec.ProviderHistory != nil && rec.ProviderHistory.ContextAttemptID == pending.token {
				if admitted {
					rec.ProviderHistory.ContextPending = false
				}
				rec.ProviderHistory.ContextAttemptID = ""
			}
		})
		mp.handoffPending = nil
	}
	s.mu.Unlock()
	return nil
}
