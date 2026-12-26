package server

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/server/idlecleanup"
	"github.com/ByteTrue/byspace/internal/store"
)

// runtimeStopProber is the safety probe a provider answers before its runtime is collected.
type runtimeStopProber interface {
	CanStopRuntime(ctx context.Context) (bool, error)
}

// startIdleRuntimeCleanup builds the idle sweep and runs it once a minute until the daemon stops.
func (s *Server) startIdleRuntimeCleanup() {
	s.idleCleanup = idlecleanup.New(idlecleanup.Options{
		Enabled:  s.idleRuntimeCleanupEnabled,
		Runtimes: s.idleRuntimeCandidates,
	})
	s.bgWg.Add(1)
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(idlecleanup.SweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.pollStop:
				return
			case <-ticker.C:
				s.mu.Lock()
				cleanup := s.idleCleanup
				s.mu.Unlock()
				if cleanup != nil {
					cleanup.Sweep()
				}
			}
		}
	}()
}

// idleCleanupRunner returns the sweep the daemon built, or nil when it never started.
func (s *Server) idleCleanupRunner() *idlecleanup.Cleanup {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleCleanup
}

// idleRuntimeCleanupEnabled reports the daemon setting. Collection is on unless it is explicitly
// switched off, and the sweep reads it on every pass, so a change takes effect without a restart.
func (s *Server) idleRuntimeCleanupEnabled() bool {
	cfg := s.store.LoadDaemonConfig()
	if cfg == nil {
		return true
	}
	value, ok := cfg["idleRuntimeCleanup"].(bool)
	if !ok {
		return true
	}
	return value
}

// idleRuntimeCandidates lists every loaded runtime for one sweep. The records and session
// references are copied under Server.mu; the durable handle and provider state are read outside
// it because they touch the session file and the provider's own locks.
func (s *Server) idleRuntimeCandidates() []idlecleanup.Candidate {
	snapshot := s.snapshotAgentRuntimes()
	candidates := make([]idlecleanup.Candidate, 0, len(snapshot))
	for _, entry := range snapshot {
		mp, rec, sess := entry.runtime, entry.agentRecord, entry.session
		candidate := idlecleanup.Candidate{
			Identity:        mp,
			AgentID:         rec.ID,
			ParentAgentID:   managedParentID(rec),
			SessionID:       nativeSessionHandle(rec),
			LastActivityAt:  idleRuntimeActivityTime(rec),
			Eligible:        func() bool { return s.idleRuntimeEligible(mp) },
			CloseIfEligible: func(revalidate func() bool) bool { return s.collectIdleRuntime(mp, revalidate) },
		}
		// A Chief session is collected whatever the setting says: its runtime is closed on purpose
		// so the next message resumes it against the current AGENTS.md.
		if s.chief != nil && s.chief.isChiefSession(rec) {
			candidate.AlwaysCollectable = true
		}
		if prober := s.idleRuntimeStopProber(rec, sess); prober != nil {
			candidate.CanStopRuntime = func(ctx context.Context) (bool, error) {
				// Unlike periodic polling, a final lookup ends on its own. Let it
				// drain within the existing probe deadline before asking the provider
				// for idle proof, rather than resetting the full idle period.
				if err := mp.waitForUsage(ctx); err != nil {
					return false, err
				}
				ok, err := prober.CanStopRuntime(ctx)
				if err != nil || !ok {
					return false, err
				}
				return s.idleRuntimePersistenceMatches(mp), nil
			}
		}
		candidates = append(candidates, candidate)
	}
	return candidates
}

// managedParentID prefers the parent field, then the label on Agent-created sessions.
func managedParentID(rec store.AgentRecord) string {
	if rec.ParentAgentID != nil && strings.TrimSpace(*rec.ParentAgentID) != "" {
		return strings.TrimSpace(*rec.ParentAgentID)
	}
	return strings.TrimSpace(parentAgentIDFromLabels(rec.Labels))
}

// idleRuntimeActivityTime is when the runtime last did work. An unreadable stamp counts as now:
// the daemon never collects a runtime on a guess.
func idleRuntimeActivityTime(rec store.AgentRecord) time.Time {
	raw := lastActivityOf(rec)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed
		}
	}
	return time.Now()
}

func (s *Server) idleRuntimeStopProber(rec store.AgentRecord, sess providers.ManagedSession) runtimeStopProber {
	if sess == nil {
		return nil
	}
	// Native adapters own these proofs, including derived provider IDs. A transport-only
	// plugin (or another adapter claiming the same name) does not inherit the capability.
	switch native := sess.(type) {
	case *providers.OMPManagedSession:
		return native
	case *providers.ACPSession:
		return native
	}
	var protocol sdk.Protocol
	if rec.CapabilitySnapshot != nil {
		protocol = rec.CapabilitySnapshot.Protocol
	}
	if protocol == "" {
		spec, _, err := s.resolveConfiguredProvider(rec.Provider)
		if err != nil {
			return nil
		}
		protocol = spec.Protocol
	}
	if !providers.CapabilitiesForProtocol(protocol).RuntimeStopProbe {
		return nil
	}
	prober, _ := sess.(runtimeStopProber)
	return prober
}

func hasNativePersistenceIdentity(sess providers.ManagedSession) bool {
	switch sess.(type) {
	case *providers.OMPManagedSession, *providers.ACPSession:
		return true
	default:
		return false
	}
}

func nativePersistenceMatches(sess providers.ManagedSession, rec store.AgentRecord) bool {
	p := rec.Persistence
	if p == nil || p.Provider != rec.Provider {
		return false
	}
	handle, ok := p.NativeHandle.(string)
	if !ok || strings.TrimSpace(handle) == "" || strings.TrimSpace(p.SessionID) == "" {
		return false
	}
	switch native := sess.(type) {
	case *providers.OMPManagedSession:
		return native.MatchesPersistence(p.SessionID, handle)
	case *providers.ACPSession:
		return native.MatchesPersistence(p.SessionID, handle)
	default:
		return false
	}
}

// collectIdleRuntime closes one runtime whose whole family was found idle. It returns false when
// the runtime has to stay: the family changed, a veto appeared, or the close failed. A false return
// restarts the full idle period.
func (s *Server) collectIdleRuntime(mp *managedPi, revalidate func() bool) bool {
	if mp == nil {
		return false
	}
	if revalidate != nil && !revalidate() {
		return false
	}
	s.mu.Lock()
	rec := mp.recordSnapshot()
	agentID := rec.ID
	s.mu.Unlock()
	if s.chief != nil && s.chief.hasActiveStream(agentID) {
		return false
	}
	if s.chief != nil && s.chief.isChiefSession(rec) {
		// A Chief runtime goes only after what it said is journalled and the region it will read on
		// resume is current. This runs while the runtime is still registered and admissible, so a
		// prompt that arrives meanwhile is admitted and the checks below keep the runtime.
		if err := s.chief.prepareChiefCollection(mp, &rec); err != nil {
			slog.Warn("idle runtime cleanup: keeping the Chief runtime, its checkpoint could not be written", "agent", agentID, "err", err)
			return false
		}
		if revalidate != nil && !revalidate() {
			return false
		}
	}

	if err := s.syncPiPersistenceChecked(mp); err != nil {
		slog.Warn("idle runtime cleanup: keeping runtime whose state could not be saved", "agent", agentID, "err", err)
		return false
	}
	if !s.idleRuntimeEligible(mp) || !s.idleRuntimePersistenceMatches(mp) {
		return false
	}
	evidence, ok := s.snapshotAgentRuntimeFor(mp)
	if !ok || !s.idleRuntimeLocalEligible(evidence) {
		return false
	}
	s.mu.Lock()
	current, ok := s.snapshotAgentRuntimeForLocked(mp)
	if !ok || !s.idleRuntimeLocalEligible(current) || !sameAgentRuntimeState(evidence, current) || mp.usageDrain() != nil {
		s.mu.Unlock()
		return false
	}
	rec = current.agentRecord
	agentID = rec.ID
	// Unregistering before the close is what makes the provider's exit silent: the exit handler
	// leaves a runtime that is no longer the registered one alone.
	s.agentRuntime.remove(agentID, mp)
	// The gate keeps a prompt or a lifecycle mutation from racing the close or resurrecting a
	// runtime that is on its way out.
	gate := s.agentRuntime.setIdleGate(agentID)
	s.mu.Unlock()
	defer s.releaseIdleGate(agentID, gate)

	for _, sub := range mp.session.ListSubagents(agentID) {
		s.broadcastSessionMsg("agent.provider_subagents.update", map[string]any{
			"kind":          "remove",
			"parentAgentId": agentID,
			"subagentId":    sub.ID,
		})
	}
	mp.clearPublishedSubagents()
	if err := mp.closeSession(); err != nil && mp.session.Status() != "closed" {
		// The runtime survived the close attempt, so it stays registered and usable.
		s.mu.Lock()
		s.agentRuntime.restore(agentID, mp)
		s.mu.Unlock()
		mp.closing.Store(false)
		slog.Warn("idle runtime cleanup: close failed, keeping the runtime", "agent", agentID, "err", err)
		return false
	}
	s.revokeAgentMCPTokenQuietly(agentID)
	s.revokeAgentCredentialQuietly(agentID)

	s.mu.Lock()
	mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.LastStatus = "closed"
		rec.LastError = nil
	})
	s.mu.Unlock()
	if s.chief != nil {
		s.chief.noteRuntimeCollected(agentID)
	}
	// Stamp the closed status onto the record that is actually stored. An agent that was archived or
	// removed on disk while its runtime was closing must not be brought back by this write.
	stored, updated, err := s.store.UpdateAgent(agentID, func(current *store.AgentRecord) bool {
		if current.ArchivedAt != nil || (hasNativePersistenceIdentity(mp.session) && !nativePersistenceMatches(mp.session, *current)) {
			return false
		}
		current.LastStatus = "closed"
		current.LastError = nil
		return true
	})
	if err != nil || !updated {
		slog.Warn("idle runtime cleanup: skipping the closed status, the stored agent changed", "agent", agentID, "err", err)
		return true
	}
	s.broadcastAgentUpdate(*stored)
	return true
}
