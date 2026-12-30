package server

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Pi and OMP supply a prompt token. Other providers can deliver a keyed
// terminal event after the next turn has already been announced.
func (s *Server) acceptsTurnEnd(mp *managedAgent, event map[string]any) bool {
	if token := eventString(event, "turnToken"); token != "" && token != mp.session.TurnToken() {
		return false
	}
	return s.acceptsTurnID(mp, eventString(event, "turnId"))
}

func (s *Server) acceptsTurnID(mp *managedAgent, id string) bool {
	if id == "" {
		return true
	}
	latest, _ := mp.turns.lookup("")
	if latest.state == turnRunning {
		return latest.id == id
	}
	known, _ := mp.turns.lookup(id)
	if known.state != turnUnknown {
		return false
	}
	// Some providers omit the start. An unfamiliar ID after a completed
	// turn needs independent evidence of admission (e.g. Chief holds its
	// reservation through the reply); an evicted ID alone is not enough.
	if latest.state == turnUnknown {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return mp.admittedPrompts > 0
}

// A callback admitted before shutdown may finish persisting while Close drains
// the provider. A deliberate runtime replacement never inherits that exception.
func (s *Server) ownsTurnLocked(mp *managedAgent, id string, seq int64) bool {
	return s.agents[id] == mp && (!mp.closing.Load() || s.closing) && mp.turnSeq == seq
}

// Inbox, attention and timeline delivery can call out to other owners. Do
// not resume publishing an outcome if those calls retired the runtime.
func (s *Server) ownsTurn(mp *managedAgent, id string, seq int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ownsTurnLocked(mp, id, seq)
}

func (s *Server) currentTurnRecord(mp *managedAgent, id string, seq int64) (store.AgentRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ownsTurnLocked(mp, id, seq) {
		return store.AgentRecord{}, false
	}
	rec := mp.recordSnapshot()
	return rec, rec.ArchivedAt == nil
}

// A terminal write can already be inside the store when the provider announces
// its next turn. Order the two commits so a cold read cannot inherit the old
// outcome while the live session has already advanced to running.
func (s *Server) commitTurnStart(mp *managedAgent, id string, seq int64, turnID, at string, poll bool) (store.AgentRecord, bool) {
	mp.projectionMu.Lock()
	defer mp.projectionMu.Unlock()
	owner, ok := s.currentTurnRecord(mp, id, seq)
	if !ok {
		return store.AgentRecord{}, false
	}
	project := func(record *store.AgentRecord) {
		record.LastStatus = "running"
		record.UpdatedAt = laterRFC3339(record.UpdatedAt, at)
		record.LastActivityAt = laterRFC3339(record.LastActivityAt, at)
	}
	_, updated, err := s.store.UpdateAgent(id, func(current *store.AgentRecord) bool {
		if !sameSessionOwner(current, owner) {
			return false
		}
		project(current)
		return true
	})
	if err != nil {
		slog.Warn("could not save turn start", "agentId", id, "error", err)
	}
	if !updated {
		return store.AgentRecord{}, false
	}
	s.mu.Lock()
	if !s.ownsTurnLocked(mp, id, seq) {
		s.mu.Unlock()
		return store.AgentRecord{}, false
	}
	mp.turnSeq++
	started := mp.mutateRecord(project)
	s.mu.Unlock()
	mp.turns.record(turnID, turnRunning, "")
	if poll {
		mp.startUsagePolling(s, mp.session)
	}
	return started, true
}

type turnEnd struct {
	usage   *sdk.AgentUsage // Only explicit per-turn values, never the session sampler.
	seq     int64           // captured at callback admission, before any provider reads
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
func (s *Server) settleTurn(mp *managedAgent, id string, end turnEnd) (turnSettlement, bool, error) {
	var rows []sdk.TimelineEntry
	if end.outcome == turnCompleted && mp.recordSnapshot().ProviderHistory != nil {
		rows = dedupeSubmittedPrompts(visibleTimelineEntries(mp.session.Timeline()))
	}
	settled := turnSettlement{timelineEndSeq: mp.session.StreamSeq()}
	if end.token != "" && end.token != mp.session.TurnToken() {
		return settled, false, nil
	}

	// Serialize the operation with new starts and manual badge changes.
	// Server.mu and the runtime record lock stay free during the write.
	mp.projectionMu.Lock()
	defer mp.projectionMu.Unlock()
	owner, ok := s.currentTurnRecord(mp, id, end.seq)
	if !ok || !s.acceptsTurnID(mp, end.id) {
		return settled, false, nil
	}
	saved, updated, err := s.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
		if !sameSessionOwner(rec, owner) {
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
	}
	s.mu.Lock()
	if !s.ownsTurnLocked(mp, id, end.seq) {
		s.mu.Unlock()
		return settled, false, nil
	}
	// The provider has finished even if its outcome could not be saved.
	// Stop only this turn's sampler, without publishing a refused transition.
	mp.stopUsagePolling()
	if err != nil || !updated {
		s.mu.Unlock()
		return settled, false, err
	}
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
	// Capture the result before releasing waiters or letting a later turn
	// overwrite the last assistant message. Notification-only turns must
	// not bounce between mutual subscribers.
	turn, _ := mp.turns.lookup(end.id)
	if end.outcome != turnCanceled && !strings.HasPrefix(turn.messageID, "notification:") {
		reason := finishReasonFinished
		if end.outcome == turnFailed {
			reason = finishReasonErrored
		}
		s.startFinishNotification(settled.snapshot, fmt.Sprintf("%s:%d", mp.runtimeID, end.seq), reason)
	}
	mp.turns.record(end.id, end.outcome, end.problem)
	return settled, true, nil
}
