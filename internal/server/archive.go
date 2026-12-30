package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

var errArchivedProviderShutdown = errors.New("archived provider shutdown incomplete")

type archiveOwner struct {
	runtime *managedAgent
	session providers.ManagedSession
}

func (owner archiveOwner) matches(mp *managedAgent) bool {
	return mp == owner.runtime && (mp == nil || sameNativeSession(mp.session, owner.session))
}

// Workspace deletion and reactivation both require the provider to finish
// delivering callbacks, not just acknowledge a close request.
func (mp *managedAgent) closeForArchive() error {
	mp.closing.Store(true)
	return mp.archiveShutdown.wait(func() error {
		mp.stopAndDrainUsage()
		mp.turns.endRuntime(turnUnknown, "")
		return closeProviderAndWait(mp.session)
	})
}

// The caller holds this Agent's lifecycle reservation. A failed provider
// close is not permission to load a second writer for the archived session.
func (s *Server) retryArchiveClose(id string) error {
	s.mu.Lock()
	mp := s.agentRuntime.pendingArchive(id)
	s.mu.Unlock()
	if mp == nil {
		return nil
	}
	if !s.registerBackgroundGoroutine() {
		return errors.New("server is closing")
	}
	defer s.bgWg.Done()
	if err := mp.closeForArchive(); err != nil {
		return err
	}
	s.finishArchiveClose(id, mp)
	return nil
}

func (s *Server) finishArchiveClose(id string, mp *managedAgent) {
	s.mu.Lock()
	s.agentRuntime.clearArchiveClose(id, mp)
	s.mu.Unlock()
}

// A cleanup error after commit must not tell clients to roll back a durable
// change. Callers that remove a checkout must still retain it on that error.
type archiveCommit struct {
	store.ArchivePlan
	shutdownErr error
}

func (s *Server) commitArchive(ctx context.Context, plan store.ArchivePlan, stamp string) (archiveCommit, error) {
	return s.commitReviewedArchive(ctx, plan, stamp, nil)
}

// Reserve in one order even when two operations start on opposite ends of
// a cyclic parent chain. These are lifecycle reservations, not state locks.
func (s *Server) commitReviewedArchive(ctx context.Context, plan store.ArchivePlan, stamp string, review *archiveReview) (archiveCommit, error) {
	// Server.Close must not snapshot the active/failed-close maps until
	// this operation has transferred ownership of every retired runtime.
	if !s.registerBackgroundGoroutine() {
		return archiveCommit{}, errors.New("server is closing")
	}
	defer s.bgWg.Done()
	ids := make([]string, 0, len(plan.Agents)+len(plan.Detached)+1)
	ids = append(ids, plan.ArchivedIDs...)
	for _, rec := range plan.Agents {
		ids = append(ids, rec.ID)
	}
	for _, rec := range plan.Detached {
		ids = append(ids, rec.ID)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		defer s.beginLifecycleMutation(id)()
		// The reservation prevents new loads but one may already have passed
		// admission. Let it register or discard its session before selecting
		// the native archive handle, never during or after the commit.
		s.mu.Lock()
		pending := s.agentLoads[id]
		s.mu.Unlock()
		if pending != nil {
			select {
			case <-pending.done:
			case <-ctx.Done():
				return archiveCommit{}, ctx.Err()
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return archiveCommit{}, err
	}
	if review != nil {
		if err := s.checkArchiveReview(ctx, plan, review); err != nil {
			return archiveCommit{}, err
		}
	}
	for _, id := range plan.ArchivedIDs {
		if err := s.retryArchiveClose(id); err != nil {
			return archiveCommit{}, err
		}
	}
	owners := make(map[string]archiveOwner, len(plan.Agents))
	for i, rec := range plan.Agents {
		mp := s.runtimeForRead(rec.ID)
		if mp == nil || mp.session == nil {
			continue
		}
		mp.projectionMu.Lock()
		owned := mp.sameRuntimeProjection(mp.recordSnapshot(), rec)
		mp.projectionMu.Unlock()
		if !owned {
			return archiveCommit{}, store.ErrArchiveChanged
		}
		owners[rec.ID] = archiveOwner{mp, mp.session}
		// A newly reported session file must be durable before losing the
		// only runtime that knows it. Never project other live fields here.
		if err := s.syncPiPersistenceChecked(mp); err != nil {
			return archiveCommit{}, wrapAgentArchivePersistenceError(err)
		}
		// Keep the original durable handoff journal. Only the session handle
		// can be newly established by this sync, not a different segment.
		plan.Agents[i].Persistence = mp.recordSnapshot().Persistence
	}
	if err := ctx.Err(); err != nil {
		return archiveCommit{}, err
	}
	// A workspace archive can still stop while waiting for an admitted load.
	// Once native archival starts, finish recording its exact stamp so Undo
	// can recover that batch, even if the initiating client disconnects.
	if len(plan.Workspaces) > 0 && plan.Project == nil {
		ctx = context.WithoutCancel(ctx)
	}
	batch := nativeArchiveBatch{s: s}
	nativeCtx, cancel := context.WithTimeout(ctx, nativeArchiveTimeout)
	defer cancel()
	for _, rec := range plan.Agents {
		entry, err := s.archiveNativeRecord(nativeCtx, rec, owners[rec.ID])
		// A project can be removed locally when a provider is offline.
		// Persistence and session-state errors are never best-effort.
		if err != nil && plan.Project != nil {
			slog.Warn("project removal: native archive failed", "agentId", rec.ID, "error", err)
			continue
		}
		if err != nil {
			return archiveCommit{}, errors.Join(err, batch.restoreActive(ctx))
		}
		if entry != nil {
			batch.archived = append(batch.archived, *entry)
		}
	}
	if !s.ownsArchive(plan.Agents, owners) {
		return archiveCommit{}, errors.Join(store.ErrArchiveChanged, batch.restoreActive(ctx))
	}
	saved, err := s.store.CommitArchive(plan, stamp)
	if err != nil {
		// Classify only on failure. A concurrent archive or a failed rollback
		// may have left some sessions archived; never reopen those sessions.
		return archiveCommit{}, wrapAgentArchivePersistenceError(errors.Join(err, batch.restoreActive(ctx)))
	}
	shutdownErr := s.retireArchivedAgents(saved, owners)
	if shutdownErr != nil {
		slog.Warn("archive committed with incomplete shutdown", "archivedAt", stamp, "error", shutdownErr)
	}
	return archiveCommit{ArchivePlan: saved, shutdownErr: shutdownErr}, nil
}

func (s *Server) ownsArchive(records []store.AgentRecord, owners map[string]archiveOwner) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range records {
		mp := s.agents[rec.ID]
		if !owners[rec.ID].matches(mp) {
			return false
		}
	}
	return true
}

// Move the whole batch out of the active registry before any Close can
// deliver a process_exit for another member. An exit during the Store commit
// can already have unregistered the captured session; it still needs draining.
// A missing key in the result means a different runtime owns that ID now.
func (s *Server) claimArchiveRuntimes(records []store.AgentRecord, owners map[string]archiveOwner) map[string]*managedAgent {
	retired := make(map[string]*managedAgent, len(records))
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range records {
		owner := owners[rec.ID]
		mp := s.agents[rec.ID]
		if mp == nil {
			mp = owner.runtime
		}
		if !owner.matches(mp) {
			continue
		}
		if mp != nil && mp.session != nil {
			s.agentRuntime.retainArchiveClose(rec.ID, mp)
		}
		s.agentRuntime.remove(rec.ID, nil)
		retired[rec.ID] = mp
	}
	return retired
}

// Every record is durable before the first close, revocation or notification.
func (s *Server) retireArchivedAgents(saved store.ArchivePlan, owners map[string]archiveOwner) error {
	retired := s.claimArchiveRuntimes(saved.Agents, owners)
	var shutdownErr error
	for _, rec := range saved.Agents {
		mp, claimed := retired[rec.ID]
		if mp != nil && mp.session != nil {
			if id, _ := mp.session.ActiveTurn(); id != "" {
				s.broadcastTurnCanceled(mp.recordSnapshot(), id, "agent archived")
			}
			if err := mp.closeForArchive(); err != nil {
				shutdownErr = errors.Join(shutdownErr, errArchivedProviderShutdown, err)
			} else {
				s.finishArchiveClose(rec.ID, mp)
			}
		}
		if claimed {
			s.revokeAgentMCPTokenQuietly(rec.ID)
			s.revokeAgentCredentialQuietly(rec.ID)
		} else {
			// Don't close or revoke a replacement. The committed archive
			// still invalidates every client's active list.
			shutdownErr = errors.Join(shutdownErr, store.ErrArchiveChanged)
		}
		s.noteAgentArchived(rec.ID)
		s.broadcastAgentUpdate(rec)
		if saved.Root != nil && rec.ID != saved.Root.ID && !isClientHiddenAgent(rec) {
			s.broadcastSessionMsg("agent_archived", map[string]any{"agentId": rec.ID, "archivedAt": *rec.ArchivedAt})
		}
	}
	for _, rec := range saved.Detached {
		if mp := s.runtimeForRead(rec.ID); mp != nil {
			rec = mp.mutateRecord(func(live *store.AgentRecord) {
				live.Detach()
				live.UpdatedAt = rec.UpdatedAt
			})
		}
		s.broadcastAgentUpdate(rec)
	}
	// Agents can spawn terminals and setup, so always stop those last.
	for _, ws := range saved.Workspaces {
		shutdownErr = errors.Join(shutdownErr,
			s.closeWorkspaceServiceTunnels(ws.WorkspaceID),
			s.stopWorkspaceTerminals(ws.WorkspaceID),
			s.stopWorkspaceSetup(ws.WorkspaceID))
	}
	return shutdownErr
}
