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

// Journal the attempt before transmission. Native user rows are not admission
// receipts: some adapters record them before rejecting a prompt. If the outcome
// cannot be saved, restoration must refuse rather than guess and re-inject.
func (s *Server) promptSession(ctx context.Context, mp *managedPi, prompt string, images []sdk.ImageContent) error {
	if mp == nil || mp.session == nil {
		return errors.New("agent session is unavailable")
	}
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
	rec.ProviderHistory.ContextAttemptID = pending.token
	if err := s.store.UpsertAgent(rec); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("save handoff attempt before dispatch: %w", err)
	}
	mp.replaceRecord(rec)
	mp.handoffPending = pending
	mp.handoffInFlight = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		mp.handoffInFlight = false
		s.mu.Unlock()
	}()
	err := s.promptSessionWithChief(sdk.WithChatHistory(ctx, rec.ProviderHistory.Context), mp, prompt, images)
	if providers.IsNativePromptRejection(err) {
		s.mu.Lock()
		saveErr := s.finishHandoffAttemptLocked(mp, pending, false)
		s.mu.Unlock()
		return errors.Join(err, saveErr)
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
	if !started && (eventType == "byspace_turn_started" || eventType == "turn_start") {
		if pending.turnID == "" {
			pending.turnID = turnID
		}
		return
	}
	if pending.turnID != "" && turnID != "" && pending.turnID != turnID {
		return
	}
	rejected := eventType == "byspace_turn_failed" && event["admissionRejected"] == true
	if !started && !rejected {
		return
	}
	if err := s.finishHandoffAttemptLocked(mp, pending, started); err != nil {
		slog.Warn("save handoff outcome", "agentId", mp.recordSnapshot().ID, "error", err)
	}
}

// Called under Server.mu. The source runtime and attempt must still own the
// result; a late rejection cannot undo an already observed native admission.
func (s *Server) finishHandoffAttemptLocked(mp *managedPi, pending *chiefTurnConfirmation, admitted bool) error {
	rec := mp.recordSnapshot()
	if s.agents[rec.ID] != mp || mp.closing.Load() || mp.handoffPending != pending ||
		rec.ProviderHistory == nil || !rec.ProviderHistory.ContextPending ||
		rec.ProviderHistory.ContextAttemptID != pending.token {
		return nil
	}
	if admitted {
		rec = mp.mutateRecord(func(rec *store.AgentRecord) { rec.ProviderHistory.ContextPending = false })
	}
	rec.ProviderHistory.ContextAttemptID = ""
	if err := s.store.UpsertAgent(rec); err != nil {
		return err
	}
	mp.mutateRecord(func(rec *store.AgentRecord) { rec.ProviderHistory.ContextAttemptID = "" })
	mp.handoffPending = nil
	return nil
}
