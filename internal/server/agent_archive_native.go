package server

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

const nativeArchiveTimeout = 20 * time.Second

func (s *Server) nativeArchiveLaunchConfig(rec store.AgentRecord) providers.LaunchConfig {
	return providers.LaunchConfig{
		Provider: rec.Provider, ProviderConfig: s.providerConfigFor(rec.Provider),
		Cwd: rec.Cwd, SessionHandle: nativeSessionHandle(rec), Env: s.agentEnv(rec),
		ProviderOptions: providerOptionsOf(rec), HomeDir: s.homeDir,
	}
}

// nativeArchiveEntry records which runtime/native session received the archive.
// Compensation must target that exact runtime and session; an agent ID may have
// been reused by a newer runtime or native session by the time it runs.
type nativeArchiveEntry struct {
	record  store.AgentRecord
	runtime *managedPi
	session providers.ManagedSession
}

// archiveNativeRecord reports whether a provider-native archive was actually
// requested. Protocols without native archive support return a nil entry.
func (s *Server) archiveNativeRecord(ctx context.Context, rec store.AgentRecord) (*nativeArchiveEntry, error) {
	s.mu.Lock()
	mp := s.agents[rec.ID]
	var mpSession providers.ManagedSession
	if mp != nil {
		mpSession = mp.session
	}
	s.mu.Unlock()
	if mp != nil && mpSession != nil {
		if native, ok := mpSession.(interface {
			ArchiveNative(context.Context, bool) error
		}); ok {
			if err := native.ArchiveNative(ctx, true); err != nil {
				return nil, err
			}
			return &nativeArchiveEntry{record: rec, runtime: mp, session: mpSession}, nil
		}
	}
	applied, err := providers.ArchiveNativeSession(ctx, s.nativeArchiveLaunchConfig(rec))
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	return &nativeArchiveEntry{record: rec}, nil
}

func sameNativeSession(left, right providers.ManagedSession) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftType := reflect.TypeOf(left)
	if leftType != reflect.TypeOf(right) || !leftType.Comparable() {
		return false
	}
	return left == right
}

func (s *Server) restoreNativeRecord(ctx context.Context, entry nativeArchiveEntry) error {
	if entry.runtime != nil && entry.session != nil {
		s.mu.Lock()
		mp := s.agents[entry.record.ID]
		var current providers.ManagedSession
		if mp != nil {
			current = mp.session
		}
		s.mu.Unlock()
		if mp == entry.runtime && sameNativeSession(current, entry.session) {
			if native, ok := current.(interface {
				ArchiveNative(context.Context, bool) error
			}); ok {
				return native.ArchiveNative(ctx, false)
			}
		}
	}
	// The original runtime is gone or replaced. Restore only the persisted handle
	// captured at archive time; never dispatch an unarchive to a new runtime merely
	// because it now owns the same agent ID.
	_, err := providers.UnarchiveNativeSession(ctx, s.nativeArchiveLaunchConfig(entry.record))
	return err
}

// nativeArchiveBatch tracks completed native archives so a later local failure
// can restore only the native sessions whose local records stayed active.
type nativeArchiveBatch struct {
	s        *Server
	archived []nativeArchiveEntry
	visited  map[string]bool
}

func (s *Server) newNativeArchiveBatch() *nativeArchiveBatch {
	return &nativeArchiveBatch{s: s, visited: make(map[string]bool)}
}

func (b *nativeArchiveBatch) archiveTree(ctx context.Context, parentID string) error {
	parent, err := b.s.store.GetAgent(parentID)
	if err != nil {
		return wrapAgentArchivePersistenceError(err)
	}
	if parent == nil {
		return errArchiveNotFound
	}
	records, err := b.s.store.ListAgents()
	if err != nil {
		return wrapAgentArchivePersistenceError(err)
	}
	var archiveTree func(store.AgentRecord) error
	archiveTree = func(current store.AgentRecord) error {
		if b.visited[current.ID] {
			return nil
		}
		b.visited[current.ID] = true
		for _, child := range records {
			if parentAgentIDFromLabels(child.Labels) != current.ID {
				continue
			}
			// An archived child can still have active descendants after a partial
			// cascade; traverse them without treating archived nodes as new work.
			if child.ArchivedAt == nil && shouldDetachFromArchivedParent(current, child) {
				continue
			}
			if err := archiveTree(child); err != nil {
				return err
			}
		}
		if current.ArchivedAt != nil {
			return nil
		}
		entry, err := b.s.archiveNativeRecord(ctx, current)
		if err != nil {
			return err
		}
		if entry != nil {
			b.archived = append(b.archived, *entry)
		}
		return nil
	}
	return archiveTree(*parent)
}

func (b *nativeArchiveBatch) archiveRecords(ctx context.Context, records []store.AgentRecord) error {
	pending := make(map[string]bool, len(records))
	for _, rec := range records {
		if rec.ArchivedAt == nil {
			pending[rec.ID] = true
		}
	}
	for _, rec := range records {
		if rec.ArchivedAt != nil {
			continue
		}
		if parentID := parentAgentIDFromLabels(rec.Labels); parentID != "" && pending[parentID] {
			continue
		}
		if err := b.archiveTree(ctx, rec.ID); err != nil {
			return err
		}
	}
	return nil
}

func (b *nativeArchiveBatch) restoreAll(ctx context.Context) error {
	entries := b.archived
	b.archived = nil
	return b.restoreEntries(ctx, entries)
}

// restoreActive unarchives native sessions whose local records stayed active.
// Local archives that succeeded keep their native archive. If the store cannot
// be read, no entry can be classified as active: leave native state untouched
// and surface the error instead of unarchiving archived records blindly.
func (b *nativeArchiveBatch) restoreActive(ctx context.Context) error {
	entries := b.archived
	b.archived = nil
	if len(entries) == 0 {
		return nil
	}
	agents, err := b.s.store.ListAgents()
	if err != nil {
		return wrapAgentArchivePersistenceError(err)
	}
	active := make(map[string]bool, len(entries))
	byID := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		byID[rec.ID] = rec
		if rec.ArchivedAt == nil {
			active[rec.ID] = true
		}
	}
	toRestore := make([]nativeArchiveEntry, 0, len(entries))
	for _, entry := range entries {
		if _, exists := byID[entry.record.ID]; exists && active[entry.record.ID] {
			toRestore = append(toRestore, entry)
		}
	}
	return b.restoreEntries(ctx, toRestore)
}

func (b *nativeArchiveBatch) restoreEntries(ctx context.Context, entries []nativeArchiveEntry) error {
	if len(entries) == 0 {
		return nil
	}
	// Compensation must finish after caller cancellation, but a stalled provider
	// must not hold Undo or archive retries open forever.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nativeArchiveTimeout)
	defer cancel()
	var restoreErr error
	for i := len(entries) - 1; i >= 0; i-- {
		if err := b.s.restoreNativeRecord(restoreCtx, entries[i]); err != nil {
			restoreErr = errors.Join(restoreErr, err)
		}
	}
	return restoreErr
}

func (s *Server) archiveAgentRecordsNative(ctx context.Context, records []store.AgentRecord) error {
	batch := s.newNativeArchiveBatch()
	if err := batch.archiveRecords(ctx, records); err != nil {
		return errors.Join(err, batch.restoreAll(ctx))
	}
	return nil
}

func (s *Server) archiveWorkspaceAgentsNative(ctx context.Context, workspaceID string, batch *nativeArchiveBatch) error {
	agents, err := s.store.ListByWorkspace(workspaceID)
	if err != nil {
		return err
	}
	// Even once cancellation would split local and native state, a stalled
	// provider must not indefinitely block Undo or the next checkout operation.
	nativeCtx, cancel := context.WithTimeout(ctx, nativeArchiveTimeout)
	defer cancel()
	return batch.archiveRecords(nativeCtx, agents)
}

// archiveAgentTreeNative completes every native archive before any local record changes.
// Detached children stay visible and therefore keep their native sessions as well.
func (s *Server) archiveAgentTreeNative(ctx context.Context, parentID string) error {
	batch := s.newNativeArchiveBatch()
	if err := batch.archiveTree(ctx, parentID); err != nil {
		return errors.Join(err, batch.restoreAll(ctx))
	}
	return nil
}
