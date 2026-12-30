package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// agentRuntime owns the lifecycle state of every live Agent. The maps live on one embedded value
// so a caller cannot invent a second registry, and every transition that replaces, retires or
// admits work on a runtime goes through the helpers in this file. Server.mu protects these maps
// together with the server-wide closing and admission gates they are checked against.
type agentRuntime struct {
	agents               map[string]*managedAgent
	agentLoads           map[string]*agentLoad
	piImports            map[string]os.FileInfo
	pendingArchiveCloses map[string]*managedAgent
	lifecycleMutations   map[string]int
	idleGates            map[string]chan struct{}
	lifecycleGates       map[string]chan struct{}
}

// The caller holds Server.mu for every state mutation below.
func (r *agentRuntime) lookup(agentID string) *managedAgent {
	if r.agents == nil {
		return nil
	}
	return r.agents[agentID]
}

func (r *agentRuntime) install(agentID string, mp *managedAgent) {
	if r.agents == nil {
		r.agents = make(map[string]*managedAgent)
	}
	r.agents[agentID] = mp
}

func (r *agentRuntime) remove(agentID string, expected *managedAgent) bool {
	current := r.lookup(agentID)
	if current == nil || (expected != nil && current != expected) {
		return false
	}
	delete(r.agents, agentID)
	return true
}

func (r *agentRuntime) take(agentID string) *managedAgent {
	current := r.lookup(agentID)
	if current != nil {
		delete(r.agents, agentID)
	}
	return current
}

func (r *agentRuntime) restore(agentID string, mp *managedAgent) bool {
	if mp == nil || r.lookup(agentID) != nil {
		return false
	}
	r.install(agentID, mp)
	return true
}

func (r *agentRuntime) pendingArchive(id string) *managedAgent {
	if r.pendingArchiveCloses == nil {
		return nil
	}
	return r.pendingArchiveCloses[id]
}

func (r *agentRuntime) retainArchiveClose(id string, mp *managedAgent) {
	if r.pendingArchiveCloses == nil {
		r.pendingArchiveCloses = make(map[string]*managedAgent)
	}
	r.pendingArchiveCloses[id] = mp
}

func (r *agentRuntime) clearArchiveClose(id string, mp *managedAgent) {
	if r.pendingArchiveCloses[id] == mp {
		delete(r.pendingArchiveCloses, id)
	}
}

func (r *agentRuntime) setIdleGate(agentID string) chan struct{} {
	if r.idleGates == nil {
		r.idleGates = make(map[string]chan struct{})
	}
	gate := make(chan struct{})
	r.idleGates[agentID] = gate
	return gate
}

// agentLoad is one in-flight start for an agent, shared by every concurrent caller.
type agentLoad struct {
	done chan struct{}
	err  error
}

func (s *Server) finishAgentLoad(agentID string, load *agentLoad, err error) {
	s.mu.Lock()
	load.err = err
	if s.agentLoads[agentID] == load {
		delete(s.agentLoads, agentID)
	}
	close(load.done)
	s.mu.Unlock()
}

func (s *Server) ensureAgentLoaded(agentID string) (*managedAgent, error) {
	s.mu.Lock()
	// A collection that is closing this agent's runtime holds a gate. Loading now would resurrect a
	// runtime that is on its way out, so wait for the release first.
	s.waitForIdleCollectionLocked(agentID)
	s.waitForLifecycleGateLocked(agentID)
	if s.closing {
		s.mu.Unlock()
		return nil, errors.New("server is closing")
	}
	if mp, ok := s.agents[agentID]; ok {
		s.mu.Unlock()
		return mp, nil
	}
	// Concurrent requests for the same agent must share one initialization. Without this, two
	// requests arriving while an agent is cold both see "not loaded" and each spawns a provider
	// process - the loser's process is orphaned and keeps the session file open.
	if pending, ok := s.agentLoads[agentID]; ok {
		s.mu.Unlock()
		<-pending.done
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return nil, errors.New("server is closing")
		}
		mp, exists := s.agents[agentID]
		loadErr := pending.err
		s.mu.Unlock()
		if exists {
			return mp, nil
		}
		if loadErr != nil {
			return nil, loadErr
		}
		return nil, fmt.Errorf("agent %s failed to load", agentID)
	}
	load := &agentLoad{done: make(chan struct{})}
	if s.agentLoads == nil {
		s.agentLoads = make(map[string]*agentLoad)
	}
	s.agentLoads[agentID] = load
	s.mu.Unlock()

	mp, err := s.loadAgentWith(agentID, load)
	s.finishAgentLoad(agentID, load, err)
	return mp, err
}

// loadAgent performs the actual read-and-spawn. A direct caller reserves its own shared flight;
// ensureAgentLoaded passes the flight it already registered.
func (s *Server) loadAgent(agentID string) (*managedAgent, error) {
	return s.loadAgentWith(agentID, nil)
}

func (s *Server) loadAgentWith(agentID string, own *agentLoad) (*managedAgent, error) {
	rec, err := s.store.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("agent not found: %s", agentID)
	}
	// An archived agent is history, not a runnable session. Resuming it would resurrect a
	// conversation the user removed from the sidebar and start spending tokens on it again.
	if rec.ArchivedAt != nil {
		return nil, fmt.Errorf("agent is archived: %s", agentID)
	}
	// A record pointing at a provider this build does not register cannot be resumed; say so
	// instead of spawning a command that does not exist. A provider the user added exists only in
	// config, so the config counts as a registration - otherwise an agent created from a profile
	// could be created but never resumed.
	if !providers.IsKnownProvider(rec.Provider) && !providers.IsConfiguredProvider(s.store.LoadDaemonConfig(), rec.Provider) {
		return nil, fmt.Errorf("agent %s references unavailable provider %q", agentID, rec.Provider)
	}
	mp, _, err := s.startOrGetAgentWith(*rec, own)
	return mp, err
}

func (s *Server) startOrGetAgent(rec store.AgentRecord) (*managedAgent, error) {
	mp, _, err := s.startOrGetAgentWith(rec, nil)
	return mp, err
}

// startOrGetAgentWith shares one launch flight for every caller that starts an Agent's runtime.
// Replacement paths (restart and external reload) call this directly and therefore join a cold
// start that was already admitted instead of launching a second provider writer. The second result
// reports whether this call launched the runtime, so a joiner does not overwrite a newer timeline
// the winner loaded.
func (s *Server) startOrGetAgentWith(rec store.AgentRecord, own *agentLoad) (result *managedAgent, launched bool, launchErr error) {
	if _, err := s.sessionProvider(rec.Provider); err != nil {
		return nil, false, err
	}
	ownsLoad := false
	for {
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return nil, false, errors.New("server is closing")
		}
		if existing, ok := s.agents[rec.ID]; ok {
			s.mu.Unlock()
			return existing, false, nil
		}
		pending := s.agentLoads[rec.ID]
		if pending != nil && pending != own {
			s.mu.Unlock()
			<-pending.done
			s.mu.Lock()
			if s.closing {
				s.mu.Unlock()
				return nil, false, errors.New("server is closing")
			}
			existing, exists := s.agents[rec.ID]
			loadErr := pending.err
			s.mu.Unlock()
			if exists {
				return existing, false, nil
			}
			if loadErr != nil {
				return nil, false, loadErr
			}
			continue
		}
		if own == nil {
			own = &agentLoad{done: make(chan struct{})}
			if s.agentLoads == nil {
				s.agentLoads = make(map[string]*agentLoad)
			}
			s.agentLoads[rec.ID] = own
			ownsLoad = true
		}
		s.mu.Unlock()
		break
	}
	if ownsLoad {
		defer func() {
			s.finishAgentLoad(rec.ID, own, launchErr)
		}()
	}
	result, launchErr = s.startPreparedAgentSession(rec)
	return result, launchErr == nil, launchErr
}

func (s *Server) startPreparedAgentSession(rec store.AgentRecord) (*managedAgent, error) {
	before := rec.Clone()
	sess, rec, err := s.prepareAgentSession(rec)
	if err != nil {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		s.revokeAgentCredentialQuietly(rec.ID)
		return nil, err
	}
	rec, err = s.commitPreparedRestore(before, rec)
	if err != nil {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		s.revokeAgentCredentialQuietly(rec.ID)
		return nil, errors.Join(err, closeProviderAndWait(sess))
	}
	return s.registerAgentSession(rec, sess)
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
func (s *Server) holdPromptAdmission(mp *managedAgent) bool {
	if mp == nil {
		return false
	}
	agentID := mp.recordSnapshot().ID
	s.mu.Lock()
	defer s.mu.Unlock()
	if mp.recordSnapshot().Rewind != nil || s.closing || s.idleRestartCommitted || s.lifecycleMutations[agentID] > 0 ||
		s.agents[agentID] != mp || mp.closing.Load() || s.idleGates[agentID] != nil || s.lifecycleGates[agentID] != nil {
		return false
	}
	mp.admittedPrompts++
	return true
}

// releasePromptAdmission hands the prompt over to the provider: from here on the runtime's own
// busy signals (an active turn, a queued message, a background terminal) keep it alive.
func (s *Server) releasePromptAdmission(mp *managedAgent) {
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
func (s *Server) admitPrompt(agentID string) (*managedAgent, error) {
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
		if mp.recordSnapshot().Rewind != nil {
			s.mu.Unlock()
			return nil, store.ErrRewindPending
		}
		mp.admittedPrompts++
		s.mu.Unlock()
		return mp, nil
	}
	return nil, fmt.Errorf("agent %s is being replaced", agentID)
}

// Reject overlapping requests instead of queuing an interrupt that could target the next turn.
// Prompt can block for the whole run. Once it exposes a turn, Stop can take ownership immediately.
type turnTransition struct{ prompting atomic.Bool }

func (s *Server) beginTurnTransition(ctx context.Context, mp *managedAgent, steer bool) (*turnTransition, error) {
	previous := mp.transition.Load()
	if previous != nil {
		if !previous.prompting.Load() {
			return nil, errors.New("turn change in progress")
		}
		if id, _ := mp.session.ActiveTurn(); id == "" {
			return nil, errors.New("prompt start in progress")
		}
	}
	change := new(turnTransition)
	if !mp.transition.CompareAndSwap(previous, change) {
		return nil, errors.New("turn change in progress")
	}
	if !steer {
		if err := mp.interruptTurn(ctx); err != nil {
			mp.transition.CompareAndSwap(change, nil)
			return nil, err
		}
	}
	// The runtime may have been reloaded while the provider was acknowledging the interrupt.
	agentID := mp.recordSnapshot().ID
	s.mu.Lock()
	current := s.agents[agentID]
	s.mu.Unlock()
	if current != mp || mp.closing.Load() {
		mp.transition.CompareAndSwap(change, nil)
		return nil, errors.New("agent runtime changed during interruption")
	}
	return change, nil
}

// A provider may acknowledge Abort before the terminal event, or reject it after a natural
// finish. Only wait while the captured turn still owns the session.
func (mp *managedAgent) interruptTurn(ctx context.Context) error {
	sess := mp.session
	turn, _ := sess.ActiveTurn()
	if turn == "" && sess.Status() != "running" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := sess.Abort(ctx)
	current, _ := sess.ActiveTurn()
	if err == nil && current == turn && (current != "" || sess.Status() == "running") {
		err = sess.WaitForFinish(ctx)
		current, _ = sess.ActiveTurn()
	}
	if current == "" && sess.Status() != "running" {
		return nil
	}
	if current != turn {
		return errors.New("active turn changed during interruption")
	}
	if err != nil {
		return err
	}
	return errors.New("turn is still active after interruption")
}

// agentRuntimeSnapshot is one consistent look at a registered Agent. The record and session
// references are copied under Server.mu; session state is read only from the snapshot, outside
// that lock, because provider sessions own their own locks.
type agentRuntimeSnapshot struct {
	runtime              *managedAgent
	agentRecord          store.AgentRecord
	session              providers.ManagedSession
	admittedPrompts      int
	settlingTurns        int
	transition           *turnTransition
	usagePolling         bool
	lifecycleMutating    bool
	loading              bool
	idleGate             bool
	lifecycleGate        bool
	runtimeClosing       bool
	serverClosing        bool
	idleRestartCommitted bool
}

func (s *Server) snapshotAgentRuntimeLocked(agentID string) (agentRuntimeSnapshot, bool) {
	mp := s.agents[agentID]
	if mp == nil {
		return agentRuntimeSnapshot{}, false
	}
	return agentRuntimeSnapshot{
		runtime:              mp,
		agentRecord:          mp.recordSnapshot(),
		session:              mp.session,
		admittedPrompts:      mp.admittedPrompts,
		settlingTurns:        mp.settlingTurns,
		transition:           mp.transition.Load(),
		usagePolling:         mp.usagePollingActive(),
		lifecycleMutating:    s.lifecycleMutations[agentID] > 0,
		loading:              s.agentLoads[agentID] != nil,
		idleGate:             s.idleGates[agentID] != nil,
		lifecycleGate:        s.lifecycleGates[agentID] != nil,
		runtimeClosing:       mp.closing.Load(),
		serverClosing:        s.closing,
		idleRestartCommitted: s.idleRestartCommitted,
	}, true
}

func (s *Server) snapshotAgentRuntimeForLocked(mp *managedAgent) (agentRuntimeSnapshot, bool) {
	if mp == nil {
		return agentRuntimeSnapshot{}, false
	}
	agentID := mp.recordSnapshot().ID
	if s.agents[agentID] != mp {
		return agentRuntimeSnapshot{}, false
	}
	snapshot, ok := s.snapshotAgentRuntimeLocked(agentID)
	if !ok || snapshot.runtime != mp {
		return agentRuntimeSnapshot{}, false
	}
	return snapshot, true
}

func (s *Server) snapshotAgentRuntime(agentID string) (agentRuntimeSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotAgentRuntimeLocked(agentID)
}

func (s *Server) snapshotAgentRuntimeFor(mp *managedAgent) (agentRuntimeSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotAgentRuntimeForLocked(mp)
}

func (s *Server) snapshotAgentRuntimesLocked() []agentRuntimeSnapshot {
	snapshots := make([]agentRuntimeSnapshot, 0, len(s.agents))
	for agentID := range s.agents {
		if snapshot, ok := s.snapshotAgentRuntimeLocked(agentID); ok {
			snapshots = append(snapshots, snapshot)
		}
	}
	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].agentRecord.ID < snapshots[j].agentRecord.ID
	})
	return snapshots
}

func (s *Server) snapshotAgentRuntimes() []agentRuntimeSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotAgentRuntimesLocked()
}

func agentRuntimeWorkInProgress(snapshots []agentRuntimeSnapshot) bool {
	for _, snapshot := range snapshots {
		if snapshot.agentRecord.ArchivedAt != nil {
			continue
		}
		if snapshot.agentRecord.LastStatus == "running" || snapshot.admittedPrompts > 0 || snapshot.settlingTurns > 0 || snapshot.transition != nil {
			return true
		}
	}
	return false
}

func agentSessionWorkPending(snapshots []agentRuntimeSnapshot) bool {
	for _, snapshot := range snapshots {
		if snapshot.agentRecord.ArchivedAt != nil {
			continue
		}
		if len(snapshot.pendingPermissions()) > 0 {
			return true
		}
	}
	return false
}

func sameAgentRuntimeMembership(a, b []agentRuntimeSnapshot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].runtime != b[i].runtime || a[i].session != b[i].session || a[i].agentRecord.ID != b[i].agentRecord.ID {
			return false
		}
		if (a[i].agentRecord.ArchivedAt == nil) != (b[i].agentRecord.ArchivedAt == nil) {
			return false
		}
	}
	return true
}

func sameAgentRuntimeState(a, b agentRuntimeSnapshot) bool {
	return a.runtime == b.runtime &&
		a.session == b.session &&
		reflect.DeepEqual(a.agentRecord, b.agentRecord) &&
		a.admittedPrompts == b.admittedPrompts &&
		a.settlingTurns == b.settlingTurns &&
		a.transition == b.transition &&
		a.usagePolling == b.usagePolling &&
		a.lifecycleMutating == b.lifecycleMutating &&
		a.loading == b.loading &&
		a.idleGate == b.idleGate &&
		a.lifecycleGate == b.lifecycleGate &&
		a.runtimeClosing == b.runtimeClosing &&
		a.serverClosing == b.serverClosing &&
		a.idleRestartCommitted == b.idleRestartCommitted
}

func (snapshot agentRuntimeSnapshot) activeTurn() (string, string) {
	if snapshot.session == nil {
		return "", ""
	}
	return snapshot.session.ActiveTurn()
}

func (snapshot agentRuntimeSnapshot) status() string {
	if snapshot.session == nil {
		return ""
	}
	return snapshot.session.Status()
}

func (snapshot agentRuntimeSnapshot) pendingPermissions() []map[string]any {
	if snapshot.session == nil {
		return nil
	}
	return snapshot.session.PendingPermissions()
}

func (snapshot agentRuntimeSnapshot) subagents() []sdk.SubagentDescriptor {
	if snapshot.session == nil {
		return nil
	}
	return snapshot.session.ListSubagents(snapshot.agentRecord.ID)
}

func (snapshot agentRuntimeSnapshot) notificationParentIdle() bool {
	if snapshot.session == nil {
		return false
	}
	status := snapshot.session.Status()
	if status != "idle" {
		return false
	}
	turn, _ := snapshot.session.ActiveTurn()
	return turn == "" && len(snapshot.session.PendingPermissions()) == 0
}

func (snapshot agentRuntimeSnapshot) idleSessionEligible() bool {
	if snapshot.session == nil {
		return false
	}
	if turnID, _ := snapshot.session.ActiveTurn(); turnID != "" {
		return false
	}
	if len(snapshot.session.PendingPermissions()) > 0 {
		return false
	}
	for _, sub := range snapshot.session.ListSubagents(snapshot.agentRecord.ID) {
		if sub.Status == "running" {
			return false
		}
	}
	return true
}

func (s *Server) idleRuntimeLocalEligible(snapshot agentRuntimeSnapshot) bool {
	if snapshot.serverClosing || snapshot.runtimeClosing || snapshot.session == nil {
		return false
	}
	if snapshot.agentRecord.ArchivedAt != nil || snapshot.agentRecord.LastStatus == "running" {
		return false
	}
	if snapshot.admittedPrompts > 0 || snapshot.settlingTurns > 0 || snapshot.transition != nil {
		return false
	}
	if snapshot.usagePolling || snapshot.loading || snapshot.lifecycleMutating || snapshot.idleGate || snapshot.lifecycleGate {
		return false
	}
	return true
}

// idleRuntimeEligible answers whether the captured runtime may be collected. Provider state and
// durable-record proof are read outside Server.mu, then the full local snapshot is compared again
// so a concurrent turn start, prompt admission or replacement vetoes collection.
func (s *Server) idleRuntimeEligible(mp *managedAgent) bool {
	if mp == nil {
		return false
	}
	for attempt := 0; attempt < 2; attempt++ {
		before, ok := s.snapshotAgentRuntimeFor(mp)
		if !ok || !s.idleRuntimeLocalEligible(before) {
			return false
		}
		if s.chief != nil && s.chief.hasActiveStream(before.agentRecord.ID) {
			return false
		}
		if !before.idleSessionEligible() {
			return false
		}
		after, ok := s.snapshotAgentRuntimeFor(mp)
		if !ok {
			return false
		}
		if !sameAgentRuntimeState(before, after) {
			continue
		}
		if s.chief != nil && s.chief.hasActiveStream(before.agentRecord.ID) {
			return false
		}
		return true
	}
	return false
}

// idleRuntimePersistenceMatches proves the runtime still owns the durable native session it would
// resume. The store read and provider identity checks happen outside Server.mu; the runtime
// snapshot is then compared again so a replacement cannot inherit the proof.
func (s *Server) idleRuntimePersistenceMatches(mp *managedAgent) bool {
	if mp == nil {
		return false
	}
	before, ok := s.snapshotAgentRuntimeFor(mp)
	if !ok || before.serverClosing || before.agentRecord.ArchivedAt != nil {
		return false
	}
	if !hasNativePersistenceIdentity(before.session) {
		after, ok := s.snapshotAgentRuntimeFor(mp)
		return ok && sameAgentRuntimeState(before, after)
	}
	stored, err := s.store.GetAgent(before.agentRecord.ID)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		return false
	}
	if !nativePersistenceMatches(before.session, before.agentRecord) || !nativePersistenceMatches(before.session, *stored) {
		return false
	}
	after, ok := s.snapshotAgentRuntimeFor(mp)
	return ok && sameAgentRuntimeState(before, after)
}
