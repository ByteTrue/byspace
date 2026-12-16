package server

import (
	"log/slog"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// isChiefSession reports whether a record is a Chief session the daemon may collect: the main session
// or a side session of the home workspace. The bridge's session list is the definition, so anything
// the idle sweep would archive is a session; the ephemeral Chief turns and the managed subagents of a
// Chief session are not sessions of their own.
func (b *chiefBridge) isChiefSession(rec store.AgentRecord) bool {
	return b.isHomeAgent(rec) && isIdleArchivableChiefSession(rec)
}

// observeContextRegion records the context region AGENTS.md carries right now and reports whether it
// differs from the region the bridge last saw. The file is the only thing every writer agrees on: a
// memory sync outside the daemon, Dream, an explicit sync trigger and idle archive all rewrite it.
func (b *chiefBridge) observeContextRegion() bool {
	region, err := chief.ContextRegion(b.workspaceDir())
	if err != nil {
		slog.Warn("chief: could not read the context region", "err", err)
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := region != b.contextRegion
	b.contextRegion = region
	return changed
}

// Dream publishes after its ephemeral turn has ended. Collect the idle main session before
// returning to the caller; a veto leaves it dirty for the ordinary turn-end retry.
func (b *chiefBridge) onDreamContextChanged() {
	if b.observeContextRegion() {
		b.markLoadedSessionsContextDirty()
	}
	if main := b.findExistingMainAgent(); main != nil {
		b.collectChangedContextRuntime(*main)
	}
}

// contextChangedAtTurnEnd looks at the context region at the end of a Chief turn and reports whether
// this session's runtime is due for collection. Every loaded Chief session runs against the AGENTS.md
// the region changed under, so all of them are flagged and not only the one that finished.
func (b *chiefBridge) contextChangedAtTurnEnd(rec store.AgentRecord) bool {
	if !b.isChiefSession(rec) {
		return false
	}
	if b.observeContextRegion() {
		b.markLoadedSessionsContextDirty()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.contextDirty[rec.ID]
}

// markLoadedSessionsContextDirty flags every loaded Chief session for collection. A session that is
// not loaded has no runtime to close and reads the current AGENTS.md when it resumes, so it is left
// alone.
func (b *chiefBridge) markLoadedSessionsContextDirty() {
	var loaded []string
	for _, rec := range b.listChiefAgents() {
		if isIdleArchivableChiefSession(rec) && b.loadedAgent(rec.ID) != nil {
			loaded = append(loaded, rec.ID)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range loaded {
		b.contextDirty[id] = true
	}
}

// collectChangedContextRuntime closes the runtime of a Chief session whose context region changed
// under it, so the next message resumes it against the current AGENTS.md. A veto leaves the flag in
// place: the end of the next completed turn tries again.
func (b *chiefBridge) collectChangedContextRuntime(rec store.AgentRecord) {
	b.mu.Lock()
	due := b.contextDirty[rec.ID]
	b.mu.Unlock()
	if !due {
		return
	}
	if cleanup := b.srv.idleCleanupRunner(); cleanup != nil {
		cleanup.Collect(rec.ID)
	}
}

// prepareChiefCollection makes a Chief runtime ready to be closed: what it said since the last
// checkpoint is journalled, and the context region it will read on resume is rebuilt from the
// workspace. Every path that closes a Chief runtime goes through the collector, so this is where
// the order the idle window follows is kept for the hourly sweep and for a context change alike.
//
// A checkpoint that could not be written is an error, and the caller keeps the runtime: closing it
// would leave the conversation out of the journal until the session is resumed and goes quiet
// again. A region that could not be rebuilt is only logged: the file on disk stays what it is, and
// the resumed runtime reads it as it is.
func (b *chiefBridge) prepareChiefCollection(mp *managedPi, rec *store.AgentRecord) error {
	if err := b.archiveSession(mp, rec); err != nil {
		return err
	}
	if _, err := chief.SyncWorkspaceContext(b.workspaceDir()); err != nil {
		slog.Warn("chief: context sync before collection failed", "agent_id", rec.ID, "err", err)
	}
	return nil
}

// noteRuntimeCollected records that the runtime of a session was closed deliberately. The region
// the next runtime will read is the one on disk now, so the bridge remembers it and the end of the
// first turn after the resume does not read the rewrite as a change. The collector calls it for
// every successful collection, whatever brought it about, so an ordinary hourly sweep cannot leave
// a stale flag behind.
func (b *chiefBridge) noteRuntimeCollected(agentID string) {
	b.observeContextRegion()
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.contextDirty, agentID)
}

// collectIdleChiefRuntime closes the runtime of a session whose idle window elapsed, so the next
// message resumes it against a freshly synced context region. The collector journals what the
// session said and rebuilds the region before it closes anything; the sweep only gets here once
// its own checkpoint is on disk, and a veto leaves the runtime for the next window.
func (b *chiefBridge) collectIdleChiefRuntime(rec store.AgentRecord) {
	if cleanup := b.srv.idleCleanupRunner(); cleanup != nil {
		cleanup.Collect(rec.ID)
	}
}
