package server

import (
	"context"
	"errors"

	"fmt"
	"log/slog"
	"strings"
	"sync"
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

type idleRuntimeSnapshot struct {
	mp   *managedPi
	rec  store.AgentRecord
	sess providers.ManagedSession
}

// idleRuntimeCandidates lists every loaded runtime for one sweep. The records are copied under the
// server mutex; the durable handle is resolved outside it because it stats the session file.
func (s *Server) idleRuntimeCandidates() []idlecleanup.Candidate {
	s.mu.Lock()
	snapshot := make([]idleRuntimeSnapshot, 0, len(s.agents))
	for _, mp := range s.agents {
		if mp == nil {
			continue
		}
		snapshot = append(snapshot, idleRuntimeSnapshot{mp: mp, rec: mp.recordSnapshot(), sess: mp.session})
	}
	s.mu.Unlock()

	candidates := make([]idlecleanup.Candidate, 0, len(snapshot))
	for _, entry := range snapshot {
		mp, rec := entry.mp, entry.rec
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
		if prober := s.idleRuntimeStopProber(rec, entry.sess); prober != nil {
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
				s.mu.Lock()
				defer s.mu.Unlock()
				return s.idleRuntimePersistenceMatchesLocked(mp), nil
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
	spec, _, err := s.resolveConfiguredProvider(rec.Provider)
	if err != nil || !providerProtocolHasRuntimeStopProbe(spec.Protocol) {
		return nil
	}
	prober, _ := sess.(runtimeStopProber)
	return prober
}

// idleRuntimeStopProber resolves only built-in protocol identities when no configuration is
// available. Server candidates use the configured resolver above.
func idleRuntimeStopProber(rec store.AgentRecord, sess providers.ManagedSession) runtimeStopProber {
	if sess == nil {
		return nil
	}
	switch native := sess.(type) {
	case *providers.OMPManagedSession:
		return native
	case *providers.ACPSession:
		return native
	}
	spec, err := providers.ResolveConfiguredProviderSpec(rec.Provider, nil, nil)
	if err != nil || !providerProtocolHasRuntimeStopProbe(spec.Protocol) {
		return nil
	}
	prober, _ := sess.(runtimeStopProber)
	return prober
}

// Native proofs authorize only the session that the daemon can actually restore. Re-read the
// durable record as well: an in-memory match cannot authorize collection after a stale write.
func (s *Server) idleRuntimePersistenceMatchesLocked(mp *managedPi) bool {
	if !hasNativePersistenceIdentity(mp.session) {
		return true
	}
	rec := mp.recordSnapshot()
	stored, err := s.store.GetAgent(rec.ID)
	return s.agents[rec.ID] == mp && err == nil && stored != nil && stored.ArchivedAt == nil &&
		nativePersistenceMatches(mp.session, rec) && nativePersistenceMatches(mp.session, *stored)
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

func providerProtocolHasRuntimeStopProbe(protocol sdk.Protocol) bool {
	switch protocol {
	case sdk.ProtocolClaudeStream, sdk.ProtocolCodexRPC, sdk.ProtocolOpenCodeHTTP, sdk.ProtocolPiRPC:
		return true
	default:
		return false
	}
}

// idleRuntimeEligible reports whether nothing is in flight on this runtime. A false answer vetoes
// collection of the runtime and of every ancestor that is waiting on it.
func (s *Server) idleRuntimeEligible(mp *managedPi) bool {
	if mp == nil {
		return false
	}
	s.mu.Lock()
	agentID := mp.recordSnapshot().ID
	registered := s.agents[agentID] == mp
	s.mu.Unlock()
	if !registered {
		return false
	}
	// The Chief bridge takes its own mutex before the server one, so its running-turn map is read
	// with s.mu released.
	if s.chief != nil && s.chief.hasActiveStream(agentID) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idleRuntimeEligibleLocked(mp)
}

func (s *Server) idleRuntimeEligibleLocked(mp *managedPi) bool {
	if s.closing || mp.session == nil {
		return false
	}
	rec := mp.recordSnapshot()
	if s.agents[rec.ID] != mp || rec.ArchivedAt != nil {
		return false
	}
	if rec.LastStatus == "running" || mp.admittedPrompts > 0 {
		return false
	}
	if mp.usagePollingActive() || s.agentLoads[rec.ID] != nil || s.lifecycleMutations[rec.ID] > 0 {
		return false
	}
	if turnID, _ := mp.session.ActiveTurn(); turnID != "" {
		return false
	}
	if len(mp.session.PendingPermissions()) > 0 {
		return false
	}
	for _, sub := range mp.session.ListSubagents(rec.ID) {
		if sub.Status == "running" {
			return false
		}
	}
	return true
}

// idleAdmissionAttempts bounds how often a prompt re-checks the runtime while a collection or a
// lifecycle mutation keeps replacing it.
const idleAdmissionAttempts = 8

// beginLifecycleMutation marks an agent as being replaced by an archive, a delete, a restart, a
// handoff or a reload, and returns the release. It waits for a collection and for another lifecycle
// mutation that is already replacing this agent's runtime: the two must never overlap, because a
// collection or mutation unregisters the runtime and closes it, and a replacement that ran in
// between would close it a second time or resurrect a runtime that is on its way out. While the
// count is non-zero the sweep vetoes the runtime and prompt admission waits on the lifecycle gate.
func (s *Server) beginLifecycleMutation(agentID string) func() {
	s.mu.Lock()
	s.waitForIdleCollectionLocked(agentID)
	s.waitForLifecycleGateLocked(agentID)
	if s.lifecycleMutations == nil {
		s.lifecycleMutations = make(map[string]int)
	}
	if s.lifecycleMutations[agentID] == 0 {
		if s.lifecycleGates == nil {
			s.lifecycleGates = make(map[string]chan struct{})
		}
		s.lifecycleGates[agentID] = make(chan struct{})
	}
	s.lifecycleMutations[agentID]++
	s.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			remaining := s.lifecycleMutations[agentID] - 1
			if remaining > 0 {
				s.lifecycleMutations[agentID] = remaining
				s.mu.Unlock()
				return
			}
			delete(s.lifecycleMutations, agentID)
			gate := s.lifecycleGates[agentID]
			delete(s.lifecycleGates, agentID)
			s.mu.Unlock()
			if gate != nil {
				close(gate)
			}
		})
	}
}

var errIdleRestartCommitted = errors.New("the daemon is restarting; reconnect and try again")

// holdPromptAdmission records a prompt the daemon has admitted for this runtime but has not handed
// to the provider yet. While the count is non-zero the runtime is not idle and must not be collected.
func (s *Server) holdPromptAdmission(mp *managedPi) bool {
	if mp == nil {
		return false
	}
	agentID := mp.recordSnapshot().ID
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.idleRestartCommitted || s.lifecycleMutations[agentID] > 0 {
		return false
	}
	mp.admittedPrompts++
	return true
}

// releasePromptAdmission hands the prompt over to the provider: from here on the runtime's own
// busy signals (an active turn, a queued message, a background terminal) keep it alive.
func (s *Server) releasePromptAdmission(mp *managedPi) {
	if mp == nil {
		return
	}
	s.mu.Lock()
	if mp.admittedPrompts > 0 {
		mp.admittedPrompts--
	}
	s.mu.Unlock()
}

// idleGateLocked returns the gate a collection registered while it closes this agent's runtime.
func (s *Server) idleGateLocked(agentID string) chan struct{} {
	if s.idleGates == nil {
		return nil
	}
	return s.idleGates[agentID]
}

func (s *Server) lifecycleGateLocked(agentID string) chan struct{} {
	if s.lifecycleGates == nil {
		return nil
	}
	return s.lifecycleGates[agentID]
}

// waitForLifecycleGateLocked blocks until the mutation replacing this agent's runtime has released
// its gate, and returns with the server mutex held.
func (s *Server) waitForLifecycleGateLocked(agentID string) {
	for {
		gate := s.lifecycleGateLocked(agentID)
		if gate == nil {
			return
		}
		s.mu.Unlock()
		<-gate
		s.mu.Lock()
	}
}

// waitForIdleCollectionLocked blocks until a collection that is closing this agent's runtime has
// released it, and returns with the server mutex held.
func (s *Server) waitForIdleCollectionLocked(agentID string) {
	for {
		gate := s.idleGateLocked(agentID)
		if gate == nil {
			return
		}
		s.mu.Unlock()
		<-gate
		s.mu.Lock()
	}
}

// waitForIdleCollection blocks until no collection is closing this agent's runtime.
func (s *Server) waitForIdleCollection(agentID string) {
	s.mu.Lock()
	s.waitForIdleCollectionLocked(agentID)
	s.mu.Unlock()
}

// releaseIdleGate lets prompts and lifecycle mutations that waited for this agent's collection
// proceed. Only the collection that registered the gate releases it.
func (s *Server) releaseIdleGate(agentID string, gate chan struct{}) {
	s.mu.Lock()
	if s.idleGates[agentID] == gate {
		delete(s.idleGates, agentID)
	}
	s.mu.Unlock()
	close(gate)
}

// admitPrompt returns the runtime a prompt must go to and marks the prompt as admitted, so a
// collection that starts before the provider takes the work leaves the runtime alone. A prompt that
// arrives while a runtime is being collected waits for the release and then resumes the agent.
func (s *Server) admitPrompt(agentID string) (*managedPi, error) {
	for attempt := 0; attempt < idleAdmissionAttempts; attempt++ {
		mp, err := s.ensureAgentLoaded(agentID)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.idleRestartCommitted {
			s.mu.Unlock()
			return nil, errIdleRestartCommitted
		}
		if gate := s.idleGateLocked(agentID); gate != nil {
			s.mu.Unlock()
			<-gate
			continue
		}
		if gate := s.lifecycleGateLocked(agentID); gate != nil {
			s.mu.Unlock()
			<-gate
			continue
		}
		if s.agents[agentID] != mp {
			// The runtime was replaced between the load and this check; look again.
			s.mu.Unlock()
			continue
		}
		mp.admittedPrompts++
		s.mu.Unlock()
		return mp, nil
	}
	return nil, fmt.Errorf("agent %s is being replaced", agentID)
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
	s.mu.Lock()
	if !s.idleRuntimeEligibleLocked(mp) || mp.usageDrain() != nil || !s.idleRuntimePersistenceMatchesLocked(mp) {
		s.mu.Unlock()
		return false
	}
	rec = mp.recordSnapshot()
	// Unregistering before the close is what makes the provider's exit silent: the exit handler
	// leaves a runtime that is no longer the registered one alone.
	delete(s.agents, agentID)
	// The gate keeps a prompt or a lifecycle mutation from racing the close or resurrecting a
	// runtime that is on its way out.
	if s.idleGates == nil {
		s.idleGates = make(map[string]chan struct{})
	}
	gate := make(chan struct{})
	s.idleGates[agentID] = gate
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
		if s.agents[agentID] == nil {
			s.agents[agentID] = mp
		}
		s.mu.Unlock()
		mp.closing.Store(false)
		slog.Warn("idle runtime cleanup: close failed, keeping the runtime", "agent", agentID, "err", err)
		return false
	}
	s.revokeAgentMCPTokenQuietly(agentID)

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
