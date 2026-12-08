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
// memory sync run outside the daemon, a Dream run, an explicit sync trigger and the idle archive all
// end up rewriting it, and the daemon hears about none of them.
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

// noteContextCollected clears the region-changed flag of a session that was collected. The collector
// calls it for every successful collection, whatever brought it about, so an ordinary hourly sweep
// cannot leave a stale flag behind.
func (b *chiefBridge) noteContextCollected(agentID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.contextDirty, agentID)
}

// syncAndCollectIdleRuntime closes the runtime of a session whose idle window elapsed, so the next
// message resumes it against a freshly synced context region. The order matters: the checkpoint is
// journalled first, then the region is rebuilt from the workspace, and only then does the runtime go.
func (b *chiefBridge) syncAndCollectIdleRuntime(rec store.AgentRecord) {
	changed, err := chief.SyncWorkspaceContext(b.workspaceDir())
	if err != nil {
		slog.Warn("chief: context sync after the idle archive failed", "agent_id", rec.ID, "err", err)
	}
	collected := false
	if cleanup := b.srv.idleCleanupRunner(); cleanup != nil {
		collected = cleanup.Collect(rec.ID)
	}
	if !changed || collected {
		// A collected session resumes against the region this sync wrote, so the end of its first
		// turn must not read the rewrite as a change. A session the collector vetoed still runs with
		// the old context, so the change stays visible for the end of its next completed turn.
		b.observeContextRegion()
	}
}
