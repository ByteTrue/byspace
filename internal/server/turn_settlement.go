package server

import (
	"log/slog"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Pi and OMP supply a prompt token. Other providers can deliver a keyed
// terminal event after the next turn has already been announced.
func (mp *managedPi) acceptsTurnEnd(event map[string]any) bool {
	if token := eventString(event, "turnToken"); token != "" && token != mp.session.TurnToken() {
		return false
	}
	return mp.acceptsTurnID(eventString(event, "turnId"))
}

func (mp *managedPi) acceptsTurnID(id string) bool {
	if id == "" {
		return true
	}
	latest, _ := mp.turns.lookup("")
	if latest.state == turnRunning {
		return latest.id == id
	}
	// Some native providers deliver an end without a start. Accept a new
	// identity, but never let a known terminal turn settle a second time.
	known, _ := mp.turns.lookup(id)
	return known.state == turnUnknown
}

// A callback admitted before shutdown may finish persisting while Close drains
// the provider. A deliberate runtime replacement never inherits that exception.
func (s *Server) ownsTurnLocked(mp *managedPi, id string, seq int64) bool {
	return s.agents[id] == mp && (!mp.closing.Load() || s.closing) && mp.turnSeq == seq
}

func (s *Server) currentTurnRecord(mp *managedPi, id string, seq int64) (store.AgentRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsTurnLocked(mp, id, seq) {
		return store.AgentRecord{}, false
	}
	rec := mp.recordSnapshot()
	return rec, rec.ArchivedAt == nil
}

type turnEnd struct {
	seq     int64 // captured at callback admission, before any provider reads
	id      string
	token   string
	at      string
	outcome turnState
	problem string
}

type turnSettlement struct {
	snapshot       store.AgentRecord
	timelineEndSeq int
	notify         bool
}

func (end turnEnd) project(rec *store.AgentRecord, rows []sdk.TimelineEntry) {
	rec.LastStatus = "idle"
	rec.UpdatedAt = laterRFC3339(rec.UpdatedAt, end.at)
	if end.outcome == turnFailed {
		rec.LastStatus = "error"
		if end.problem != "" {
			rec.LastError = &end.problem
		}
	}
	if end.outcome == turnCompleted && rec.ProviderHistory != nil {
		rec.ProviderHistory.Snapshot = rows
	}
}

// These reads can block across a new turn, archive or delete. A rename or usage
// update, in contrast, must survive without preventing the status projection.
func (s *Server) settleTurn(mp *managedPi, id string, end turnEnd) (turnSettlement, bool, error) {
	var rows []sdk.TimelineEntry
	if end.outcome == turnCompleted && mp.recordSnapshot().ProviderHistory != nil {
		rows = dedupeSubmittedPrompts(visibleTimelineEntries(mp.session.Timeline()))
	}
	settled := turnSettlement{timelineEndSeq: mp.session.StreamSeq()}
	if end.token != "" && end.token != mp.session.TurnToken() {
		return settled, false, nil
	}

	// Commit the outcome and badge together. Order their projection with manual
	// attention changes, without holding any state lock across storage.
	mp.attentionWriteMu.Lock()
	defer mp.attentionWriteMu.Unlock()
	owner, ok := s.currentTurnRecord(mp, id, end.seq)
	if !ok || !mp.acceptsTurnID(end.id) {
		return settled, false, nil
	}
	saved, updated, err := s.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
		if rec.ArchivedAt != nil || rec.Provider != owner.Provider ||
			(owner.Persistence != nil && !samePersistenceIdentity(rec.Persistence, owner.Persistence)) ||
			(owner.ProviderHistory != nil && !sameHandoffTarget(rec, owner)) {
			return false
		}
		end.project(rec, rows)
		if end.outcome != turnCanceled && !rec.RequiresAttention {
			reason := AttentionReasonFinished
			if end.outcome == turnFailed {
				reason = AttentionReasonError
			}
			rec.RequiresAttention, rec.AttentionReason, rec.AttentionTimestamp = true, &reason, &end.at
			settled.notify = true
		}
		return true
	})
	if err != nil {
		slog.Warn("could not save agent turn", "agentId", id, "outcome", end.outcome, "error", err)
		return settled, false, err
	}
	if !updated {
		return settled, false, nil
	}
	s.mu.Lock()
	if !s.ownsTurnLocked(mp, id, end.seq) {
		s.mu.Unlock()
		return settled, false, nil
	}
	mp.stopUsagePolling()
	mp.inboxWakePending = true
	settled.snapshot = mp.mutateRecord(func(rec *store.AgentRecord) {
		end.project(rec, rows)
		if settled.notify {
			rec.RequiresAttention, rec.AttentionReason, rec.AttentionTimestamp = true, saved.AttentionReason, saved.AttentionTimestamp
		}
	})
	s.mu.Unlock()
	if end.outcome == turnFailed {
		end.problem = derefOr(settled.snapshot.LastError, "Agent failed")
	}
	mp.turns.record(end.id, end.outcome, end.problem)
	return settled, true, nil
}
