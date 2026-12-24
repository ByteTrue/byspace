package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func (s *Server) nativeArchiveLaunchConfig(rec store.AgentRecord) providers.LaunchConfig {
	return providers.LaunchConfig{
		Provider: rec.Provider, ProviderConfig: s.providerConfigFor(rec.Provider),
		Cwd: rec.Cwd, SessionHandle: nativeSessionHandle(rec), Env: s.agentEnv(rec),
		ProviderOptions: providerOptionsOf(rec), HomeDir: s.homeDir,
	}
}

// archiveNativeRecord reports whether a provider-native archive was actually
// requested. Protocols without native archive support return false.
func (s *Server) archiveNativeRecord(ctx context.Context, rec store.AgentRecord) (bool, error) {
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		if native, ok := mp.session.(interface {
			ArchiveNative(context.Context, bool) error
		}); ok {
			if err := native.ArchiveNative(ctx, true); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	return providers.ArchiveNativeSession(ctx, s.nativeArchiveLaunchConfig(rec))
}

func (s *Server) restoreNativeRecord(ctx context.Context, rec store.AgentRecord) error {
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		if native, ok := mp.session.(interface {
			ArchiveNative(context.Context, bool) error
		}); ok {
			return native.ArchiveNative(ctx, false)
		}
	}
	_, err := providers.UnarchiveNativeSession(ctx, s.nativeArchiveLaunchConfig(rec))
	return err
}

// nativeArchiveBatch tracks completed native archives so a later local failure
// can restore providers that are still active locally.
type nativeArchiveBatch struct {
	s        *Server
	archived []store.AgentRecord
}

func (s *Server) newNativeArchiveBatch() *nativeArchiveBatch {
	return &nativeArchiveBatch{s: s}
}

func (b *nativeArchiveBatch) archiveTree(ctx context.Context, parentID string) error {
	parent, err := b.s.store.GetAgent(parentID)
	if err != nil {
		return err
	}
	if parent == nil {
		return fmt.Errorf("agent not found: %s", parentID)
	}
	records, err := b.s.store.ListAgents()
	if err != nil {
		return err
	}
	var archiveTree func(store.AgentRecord) error
	archiveTree = func(current store.AgentRecord) error {
		for _, child := range records {
			if child.ArchivedAt != nil || parentAgentIDFromLabels(child.Labels) != current.ID ||
				shouldDetachFromArchivedParent(current, child) {
				continue
			}
			if err := archiveTree(child); err != nil {
				return err
			}
		}
		applied, err := b.s.archiveNativeRecord(ctx, current)
		if err != nil {
			return err
		}
		if applied {
			b.archived = append(b.archived, current)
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
// Local archives that succeeded keep their native archive.
func (b *nativeArchiveBatch) restoreActive(ctx context.Context) error {
	entries := b.archived
	b.archived = nil
	if len(entries) == 0 {
		return nil
	}
	agents, err := b.s.store.ListAgents()
	if err != nil {
		return errors.Join(err, b.restoreEntries(ctx, entries))
	}
	active := make(map[string]bool, len(entries))
	byID := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		byID[rec.ID] = rec
		if rec.ArchivedAt == nil {
			active[rec.ID] = true
		}
	}
	toRestore := make([]store.AgentRecord, 0, len(entries))
	for _, rec := range entries {
		if _, exists := byID[rec.ID]; exists && active[rec.ID] {
			toRestore = append(toRestore, rec)
		}
	}
	return b.restoreEntries(ctx, toRestore)
}

func (b *nativeArchiveBatch) restoreEntries(ctx context.Context, entries []store.AgentRecord) error {
	if len(entries) == 0 {
		return nil
	}
	restoreCtx := context.WithoutCancel(ctx)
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
	nativeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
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
