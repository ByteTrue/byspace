package server

import (
	"errors"
	"slices"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// Terminal starts span process creation and registration. Neither a live
// terminal snapshot nor an Agent lifecycle reservation covers that interval.
// Fail on overlap instead of waiting while teardown may call the daemon.
type terminalReservation struct {
	ids     []string
	path    string
	archive bool
}

func (s *Server) reserveTerminalStart(id, cwd string) (func(), error) {
	release, err := s.workspaceOperations.reserveTerminal(&terminalReservation{ids: []string{id}, path: worktreeLifecycleKey(cwd)})
	if err != nil {
		return nil, err
	}
	if id != "" {
		w, ok, err := s.queries().workspaceRecord(id)
		if err != nil {
			release()
			return nil, err
		}
		if ok && w.ArchivedAt != nil {
			release()
			return nil, errors.New("Workspace is archived")
		}
	}
	return release, nil
}

func (s *Server) reserveArchiveTerminals(plan store.ArchivePlan) (func(), error) {
	r := &terminalReservation{archive: true}
	for _, w := range plan.Workspaces {
		r.ids = append(r.ids, w.WorkspaceID)
		if plan.Project == nil && !w.IsScheduledLocalRun() {
			if owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), w.Cwd); owned.Owned {
				r.path = worktreeLifecycleKey(owned.Path)
			}
		}
	}
	return s.workspaceOperations.reserveTerminal(r)
}

func (ops *workspaceOperations) reserveTerminal(r *terminalReservation) (func(), error) {
	ops.mu.Lock()
	defer ops.mu.Unlock()
	for _, active := range ops.terminalReservations {
		if !r.archive && !active.archive {
			continue
		}
		for _, id := range r.ids {
			if slices.Contains(active.ids, id) {
				return nil, errReviewChanged
			}
		}
		if r.path != "" && active.path != "" && (r.archive && pathutil.IsWithin(r.path, active.path) || active.archive && pathutil.IsWithin(active.path, r.path)) {
			return nil, errReviewChanged
		}
	}
	ops.terminalReservations = append(ops.terminalReservations, r)
	return func() {
		ops.mu.Lock()
		defer ops.mu.Unlock()
		ops.terminalReservations = slices.DeleteFunc(ops.terminalReservations, func(active *terminalReservation) bool { return active == r })
	}, nil
}
