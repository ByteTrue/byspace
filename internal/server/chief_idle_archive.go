package server

import (
	"context"
	"log/slog"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// noteActivity records that a Chief session was active at the injected clock.
//
// The idle window is measured from here rather than from a record timestamp: a turn that ends, fails
// or is cancelled counts as activity even when nothing refreshes the record, and the hooks are the
// only place that knows.
func (b *chiefBridge) noteActivity(agentID string) {
	b.mu.Lock()
	clock := b.now
	b.mu.Unlock()
	at := time.Now()
	if clock != nil {
		at = clock()
	}
	b.noteActivityAt(agentID, at)
}

// noteActivityAt records activity at an explicit moment. The sweep uses it to seed a session it has
// never seen and to mark a session it has just archived.
func (b *chiefBridge) noteActivityAt(agentID string, at time.Time) {
	if agentID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lastActivity == nil {
		b.lastActivity = make(map[string]time.Time)
	}
	b.lastActivity[agentID] = at
	delete(b.archiveRetryAt, agentID)
	delete(b.archiveRetryDelay, agentID)
}

func (b *chiefBridge) lastActivityAt(agentID string) (time.Time, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, seen := b.lastActivity[agentID]
	return at, seen
}

// pruneLastActivity forgets sessions that are no longer Chief sessions, so a window never carries
// over to a record that has been archived, renamed or removed.
func (b *chiefBridge) pruneLastActivity(sessions []store.AgentRecord) {
	keep := make(map[string]bool, len(sessions))
	for _, rec := range sessions {
		keep[rec.ID] = true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.lastActivity {
		if !keep[id] {
			delete(b.lastActivity, id)
		}
	}
	for id := range b.archiveRetryAt {
		if !keep[id] {
			delete(b.archiveRetryAt, id)
		}
	}
	for id := range b.archiveRetryDelay {
		if !keep[id] {
			delete(b.archiveRetryDelay, id)
		}
	}
}

// noteTelegramActivity records activity for the Chief session a Telegram message addresses, if that
// session already exists. Commands count as activity too, and nothing is created here: /help must not
// conjure the main session into existence.
func (b *chiefBridge) noteTelegramActivity(sessionKey string) {
	for _, rec := range b.listChiefAgents() {
		if rec.Labels[agentlabels.ChiefSessionKeyLabel] == sessionKey ||
			(sessionKey == "" && agentlabels.IsChiefMainSession(rec.Labels)) {
			b.noteActivity(rec.ID)
			return
		}
	}
}

// isIdleArchivableChiefSession reports whether a record from the bridge's session list is a session
// the idle sweep may archive.
//
// The bridge's list is the definition of "is a Chief session", so side sessions and the main session
// are treated alike. Two kinds of record in that list are not sessions: the ephemeral Chief turns
// (the archiver and Dream agents, which the sweep must never archive), and a managed subagent of a
// Chief session — its transcript belongs to the session that spawned it, and journalling it under
// that session's key would mix two conversations into one journal.
func isIdleArchivableChiefSession(rec store.AgentRecord) bool {
	if rec.Labels[agentlabels.ChiefEphemeralSessionLabel] == "true" {
		return false
	}
	if rec.ParentAgentID != nil && *rec.ParentAgentID != "" {
		return false
	}
	return parentAgentIDFromLabels(rec.Labels) == ""
}

// loadedAgent returns the runtime of an agent that is already loaded, and nil otherwise. The idle
// path only ever reads this map: waking a closed session to archive it is a different concern, and
// a sweep must never resume one.
func (b *chiefBridge) loadedAgent(agentID string) *managedPi {
	b.srv.mu.Lock()
	defer b.srv.mu.Unlock()
	return b.srv.agents[agentID]
}

func (b *chiefBridge) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// sweepIdleSessions archives a checkpoint for every loaded Chief session that has been quiet for the
// whole configured window. A window of 0 turns idle archiving off.
//
// Archiving goes through the session's existing archive path, which serialises per session and does
// nothing when there is nothing new to journal. The sweep never compacts a provider context, never
// prompts a session and never sends anything to the main session: an idle archive only writes what
// the session already said.
//
// now is the moment the sweep runs for, so a test drives the window with an injected clock instead
// of waiting for it to pass.
func (b *chiefBridge) sweepIdleSessions(now time.Time) {
	if b.isClosed() {
		return
	}
	sessions := b.listChiefAgents()
	b.pruneLastActivity(sessions)

	window := time.Duration(b.loadConfig().SessionTTLMinutes) * time.Minute
	if window <= 0 {
		return
	}

	for i := range sessions {
		rec := sessions[i]
		if !isIdleArchivableChiefSession(rec) {
			continue
		}
		mp := b.loadedAgent(rec.ID)
		if mp == nil || mp.session == nil {
			continue
		}
		last, seen := b.lastActivityAt(rec.ID)
		if !seen {
			// First sight: a session that was loaded without any hook still has to be quiet for a
			// whole window before anything is archived.
			b.noteActivityAt(rec.ID, now)
			continue
		}
		if now.Sub(last) < window {
			continue
		}
		if b.archiveRetryPending(rec.ID, now) {
			continue
		}
		if b.chiefSessionBusy(mp, &rec) {
			continue
		}
		if b.isClosed() {
			return
		}
		result, err := b.archiveSessionForIdle(b.srv.backgroundContext(), mp, &rec)
		if err != nil {
			if isTransientProviderError(err) {
				// A transient provider failure retries after a short bounded backoff instead of
				// waiting another full idle window; keep lastActivity so the session stays idle.
				delay := b.scheduleArchiveRetry(rec.ID, now)
				slog.Warn("chief: idle archive failed", "agent_id", rec.ID, "err", err, "retry_in", delay.String())
				continue
			}
			slog.Warn("chief: idle archive failed", "agent_id", rec.ID, "err", err)
			// Ordinary failures wait a full quiet window before trying again.
			b.noteActivityAt(rec.ID, now)
			continue
		}
		// The checkpoint is on disk now. If this provider can seed a fresh session, carry the
		// checkpoint and recent conversation into the next runtime; otherwise keep the existing
		// archive-and-collect behavior.
		if plan := b.planIdleHandoff(mp, &rec, result, mp.session.Timeline()); plan != nil {
			if handoffErr := b.rotateIdleSession(mp, rec, *plan); handoffErr != nil {
				slog.Warn("chief: idle handoff failed; keeping the session", "agent_id", rec.ID, "err", handoffErr)
			}
			// Recording activity clears any retry state and starts the next idle window.
			b.noteActivityAt(rec.ID, now)
			continue
		}
		b.noteActivityAt(rec.ID, now)
		b.collectIdleChiefRuntime(rec)
	}
}

// chiefSessionBusy reports whether a session is doing something, in which case it is not idle no
// matter how long ago its last activity was recorded.
func (b *chiefBridge) chiefSessionBusy(mp *managedPi, rec *store.AgentRecord) bool {
	if turnID, _ := mp.session.ActiveTurn(); turnID != "" || mp.session.Status() == "running" {
		return true
	}
	if rec.LastStatus == "running" {
		return true
	}
	if len(mp.session.PendingPermissions()) > 0 {
		return true
	}
	b.mu.Lock()
	stream := b.streams[rec.ID]
	b.mu.Unlock()
	if stream != nil {
		// An automatic Chief turn (cron, heartbeat, dream) or a Telegram prompt is in flight.
		return true
	}
	if b.chiefManagedChildRunning(rec.ID) {
		return true
	}
	for _, sub := range mp.session.ListSubagents(rec.ID) {
		if sub.Status == "running" {
			return true
		}
	}
	// Providers that keep background terminals expose them through an optional interface.
	manager, ok := mp.session.(interface {
		ManageBackgroundTerminal(ctx context.Context, taskID string) ([]sdk.BackgroundTask, error)
	})
	if !ok {
		return false
	}
	tasks, err := manager.ManageBackgroundTerminal(context.Background(), "")
	if err != nil {
		// The roster could not be read, so background work cannot be ruled out: treat the session
		// as busy and look again on the next sweep.
		return true
	}
	for _, task := range tasks {
		if task.Status == "running" {
			return true
		}
	}
	return false
}

// chiefManagedChildRunning reports whether a managed subagent of the session is still running.
func (b *chiefBridge) chiefManagedChildRunning(agentID string) bool {
	records, err := b.srv.store.ListAgents()
	if err != nil {
		// Without the roster a running subagent cannot be ruled out.
		return true
	}
	for i := range records {
		child := records[i]
		if child.ArchivedAt != nil {
			continue
		}
		parent := parentAgentIDFromLabels(child.Labels)
		if child.ParentAgentID != nil && *child.ParentAgentID != "" {
			parent = *child.ParentAgentID
		}
		if parent != agentID {
			continue
		}
		if child.LastStatus == "running" {
			return true
		}
		if mp := b.loadedAgent(child.ID); mp != nil && mp.session != nil {
			if turnID, _ := mp.session.ActiveTurn(); turnID != "" || mp.session.Status() == "running" {
				return true
			}
		}
	}
	return false
}

// startChiefIdleSweep starts the server-owned goroutine that archives idle Chief sessions. It stops
// with the server: Close closes pollStop and waits on bgWg, so an archive that is already running
// finishes instead of being cut off mid-journal.
func (s *Server) startChiefIdleSweep() {
	if s.chief == nil {
		return
	}
	interval := s.chief.idleSweepInterval
	if interval <= 0 {
		return
	}
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-s.pollStop:
				return
			case <-ticker.C:
				s.chief.sweepIdleSessions(time.Now())
			}
		}
	}()
}
