package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
)

// Restore the base-port ownership before scripts can allocate ports. Only the
// exact registered worktree can receive a restored assignment.
func (s *Server) restoreWorktreePorts() error {
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return err
	}
	s.worktreePorts = make(map[string]*workspaceScript)
	for _, rec := range records {
		port := rec.WorktreePort
		if rec.Kind != "worktree" || rec.IsScheduledLocalRun() || rec.ArchivedAt != nil || port == nil ||
			port.Cwd != rec.Cwd || port.Port < 1 || port.Port > 65535 {
			continue
		}
		owner := &workspaceScript{WorkspaceID: rec.WorkspaceID, Name: "worktree setup", Cwd: rec.Cwd, Port: port.Port}
		if s.scriptPorts.reserve(owner, port.Port) {
			s.worktreePorts[rec.WorkspaceID] = owner
		}
	}
	return nil
}

func (s *Server) assignWorktreePort(workspaceID, cwd string) error {
	s.worktreePortMu.Lock()
	defer s.worktreePortMu.Unlock()
	rec, ok := s.workspaceRecord(workspaceID)
	if !ok || rec.Cwd != cwd || rec.ArchivedAt != nil {
		return errors.New("workspace changed during setup")
	}
	if rec.Kind != "worktree" || rec.IsScheduledLocalRun() {
		return nil
	}
	if owner := s.worktreePorts[workspaceID]; owner != nil {
		if owner.Cwd == cwd {
			if !isPortFree(owner.Port) || isPortOpen(owner.Port) {
				return fmt.Errorf("worktree port %d is already in use", owner.Port)
			}
			return nil
		}
		s.scriptPorts.release(owner, owner.Port)
		delete(s.worktreePorts, workspaceID)
	}
	owner := &workspaceScript{WorkspaceID: workspaceID, Name: "worktree setup", Cwd: cwd}
	preferred := 0
	if saved := rec.WorktreePort; saved != nil && saved.Cwd == cwd && saved.Port > 0 && saved.Port <= 65535 {
		preferred = saved.Port
	}
	port, err := s.scriptPorts.Allocate(owner, 0, preferred)
	if err != nil {
		return err
	}
	owner.Port = port
	updated, err := s.store.UpdateWorkspace(workspaceID, func(current *store.WorkspaceRecord) error {
		if current.Cwd != cwd || current.ArchivedAt != nil {
			return errors.New("workspace changed during setup")
		}
		current.WorktreePort = &store.WorktreePort{Cwd: cwd, Port: port}
		return nil
	})
	if err != nil || updated == nil {
		s.scriptPorts.release(owner, port)
		if err != nil {
			return err
		}
		return errors.New("workspace changed during setup")
	}
	s.worktreePorts[workspaceID] = owner
	return nil
}

func (s *Server) worktreePortEnv(rec store.WorkspaceRecord) map[string]string {
	s.worktreePortMu.Lock()
	defer s.worktreePortMu.Unlock()
	if owner := s.worktreePorts[rec.WorkspaceID]; owner != nil && owner.Cwd == rec.Cwd {
		return map[string]string{"BYSPACE_WORKTREE_PORT": strconv.Itoa(owner.Port)}
	}
	return nil
}

func (s *Server) releaseArchivedWorktreePort(workspaceID string) {
	s.worktreePortMu.Lock()
	defer s.worktreePortMu.Unlock()
	if owner := s.worktreePorts[workspaceID]; owner != nil {
		s.scriptPorts.release(owner, owner.Port)
		delete(s.worktreePorts, workspaceID)
	}
}

func (s *Server) terminalWorktreeEnv(ctx context.Context, workspaceID, cwd string) map[string]string {
	if workspaceID == "" {
		return nil
	}
	rec, ok := s.workspaceRecord(workspaceID)
	if !ok || rec.Kind != "worktree" || rec.ArchivedAt != nil || !pathutil.IsWithin(rec.Cwd, cwd) {
		return nil
	}
	root, knownRoot := resolveLifecyclePath(rec.Cwd)
	path, knownPath := resolveLifecyclePath(cwd)
	if !knownRoot || !knownPath || !pathutil.IsWithin(root, path) {
		return nil
	}
	if source, err := checkoutBlock(rec); err != nil || source != nil {
		return nil
	}
	env := s.worktreeIdentityEnv(ctx, workspaceID, rec.Cwd, "")
	maps.Copy(env, s.worktreePortEnv(rec))
	return env
}
