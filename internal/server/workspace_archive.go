package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/proc"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// archiveWorkspaces archives workspace records and then deletes the BySpace-owned worktree behind
// them once nothing references it any more.
//
// Ported from archiveByScope in the archived Node daemon. Three rules are load-bearing:
//
//   - Whether the directory is deleted is derived from the records on disk every time, never from
//     the client's request. A request-time flag cannot see the sibling workspace the user created
//     on the same checkout ten seconds ago, and deleting the directory takes that workspace's
//     working tree with it.
//   - Only BySpace-owned worktrees are deleted. A checkout the user made by hand is not ours.
//   - The teardown commands run before the delete and a failure keeps the directory. Deleting on a
//     failed teardown removes the evidence needed to fix it.
//
// Returns a message describing why the directory is still on disk, or nil when it is gone (or was
// never ours to remove).
func (s *Server) archiveWorkspaces(ctx context.Context, ids []string, now string) (*string, bool, string, error) {
	// Native archival is the fallible remote phase. Finish it for every workspace before
	// mutating any local records, so a later failure cannot leave a half-archived batch.
	for _, id := range ids {
		rec, ok := s.workspaceRecord(id)
		if !ok || rec.ArchivedAt != nil {
			continue
		}
		if err := s.prepareArchivedWorkspaceNative(ctx, id); err != nil {
			return nil, false, "", err
		}
	}
	archived := make([]store.WorkspaceRecord, 0, len(ids))
	for _, id := range ids {
		rec, ok := s.workspaceRecord(id)
		if !ok {
			continue
		}
		already := rec.ArchivedAt != nil
		if !already {
			s.teardownArchivedWorkspaceLocal(id, now)
			if _, err := s.store.ArchiveWorkspace(id, now); err != nil {
				return nil, false, "", err
			}
			rec.ArchivedAt = &now
			if prj, ok := s.projectForWorkspace(rec.ProjectID); ok {
				s.broadcastWorkspaceUpsert(rec, prj)
			}
		}
		if err := s.releaseArchivedWorkspaceObservation(ctx, id); err != nil {
			return nil, false, "", err
		}
		archived = append(archived, rec)
	}
	if len(archived) == 0 {
		return nil, false, "", nil
	}
	directoryError, cleanupPending, cleanupKey := s.removeArchivedWorktree(ctx, archived[0])
	return directoryError, cleanupPending, cleanupKey, nil
}

// adoptWorktreePlacement gives a workspace created on a BySpace worktree directory the worktree
// facts the record would have had if the worktree had been created through the worktree RPC.
//
// Without them a second workspace on the same checkout calls itself an ordinary local checkout:
// the sidebar loses the worktree badge, and archiving either workspace cannot tell that the
// directory is BySpace's to delete once both are gone.
func (s *Server) adoptWorktreePlacement(ctx context.Context, rec *store.WorkspaceRecord) {
	if rec.IsBySpaceOwnedWorktree {
		return
	}
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
	root := ""
	if ownership.Owned {
		root = filepath.Clean(ownership.Path)
		rec.IsBySpaceOwnedWorktree = true
	} else {
		var linked bool
		root, linked = linkedWorktreeRoot(ctx, rec.Cwd)
		if !linked {
			return
		}
	}
	rec.Kind = "worktree"
	rec.WorktreeRoot = &root
	if repoRoot := workspace.WorktreeMainRepoRoot(ctx, root); repoRoot != "" {
		rec.MainRepoRoot = &repoRoot
	}
	_ = s.store.UpsertWorkspace(*rec)
}

// workspaceRecord reads one workspace record, archived or not.
func (s *Server) workspaceRecord(workspaceID string) (store.WorkspaceRecord, bool) {
	list, err := s.store.ListWorkspaces()
	if err != nil {
		return store.WorkspaceRecord{}, false
	}
	for _, rec := range list {
		if rec.WorkspaceID == workspaceID {
			return rec, true
		}
	}
	return store.WorkspaceRecord{}, false
}

var errWorktreeStillReferenced = errors.New("worktree has an active workspace reference")

type worktreeCleanupTarget struct {
	workspaceID string
	path        string
	repoRoot    string
}

// removeArchivedWorktree performs one-time archive preparation, then deletes an immutable target.
// Deferred cleanup reuses only the target and its safety checks, never project teardown hooks.
func (s *Server) removeArchivedWorktree(ctx context.Context, rec store.WorkspaceRecord) (*string, bool, string) {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
	if !ownership.Owned {
		if !rec.IsBySpaceOwnedWorktree {
			return nil, false, ""
		}
		message := "refusing to remove worktree outside BySpace management: " + filepath.Clean(rec.Cwd)
		return &message, false, ""
	}
	target := worktreeCleanupTarget{
		workspaceID: rec.WorkspaceID,
		path:        filepath.Clean(ownership.Path),
	}
	if err := s.checkWorktreeCleanupTarget(target); err != nil {
		if errors.Is(err, errWorktreeStillReferenced) {
			return nil, false, ""
		}
		message := err.Error()
		return &message, false, ""
	}

	if message := s.runWorktreeTeardownCommands(ctx, target.path, rec.WorkspaceID); message != nil {
		return message, false, ""
	}

	if rec.MainRepoRoot != nil {
		target.repoRoot = strings.TrimSpace(*rec.MainRepoRoot)
	}
	if target.repoRoot == "" {
		target.repoRoot = workspace.WorktreeMainRepoRoot(ctx, target.path)
	}
	if target.repoRoot != "" {
		target.repoRoot = filepath.Clean(target.repoRoot)
	}
	var deleteErr error
	_ = s.withWorktreeLifecycle(target.path, func() error {
		deleteErr = s.deleteWorktreeCleanupTarget(ctx, target)
		return nil
	})
	if deleteErr != nil {
		if errors.Is(deleteErr, errWorktreeStillReferenced) {
			return nil, false, ""
		}
		s.scheduleWorktreeCleanup(target)
		message := deleteErr.Error()
		return &message, true, worktreeCleanupKey(target.path)
	}
	return nil, false, ""
}

func (s *Server) checkWorktreeCleanupTarget(target worktreeCleanupTarget) error {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), target.path)
	if !ownership.Owned || !pathutil.AreEquivalent(ownership.Path, target.path) {
		return errors.New("refusing to remove worktree outside BySpace management: " + target.path)
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return errors.New("cannot read workspaces: " + err.Error())
	}
	if worktreeStillReferenced(records, target.path) {
		return errWorktreeStillReferenced
	}
	return nil
}

func (s *Server) deleteWorktreeCleanupTarget(ctx context.Context, target worktreeCleanupTarget) error {
	deleteWorktree := s.deleteOwnedWorktree
	if deleteWorktree == nil {
		deleteWorktree = workspace.DeleteOwnedWorktreeWithGuard
	}
	return deleteWorktree(ctx, target.repoRoot, target.path, func() error {
		return s.checkWorktreeCleanupTarget(target)
	})
}

// worktreeStillReferenced reports whether an active workspace is checked out at path.
//
// The check runs over the records on disk rather than over the caller's intent: the request names
// the workspace it wants archived, and the directory only becomes garbage when nothing else (for
// example a second workspace created on the same checkout) still uses it.
func worktreeStillReferenced(records []store.WorkspaceRecord, path string) bool {
	for _, rec := range records {
		if rec.ArchivedAt != nil {
			continue
		}
		if pathutil.AreEquivalent(rec.Cwd, path) || pathutil.IsWithin(path, rec.Cwd) {
			return true
		}
		if rec.WorktreeRoot != nil && pathutil.AreEquivalent(*rec.WorktreeRoot, path) {
			return true
		}
	}
	return false
}

// runWorktreeTeardownCommands runs `worktree.teardown` from the worktree's byspace.json.
//
// The commands belong to the project, so a failure is reported rather than swallowed: the archive
// itself already succeeded, and the client shows the two separately.
func (s *Server) runWorktreeTeardownCommands(ctx context.Context, worktreePath, workspaceID string) *string {
	commands := workspace.ReadTeardownCommands(worktreePath)
	identityEnv := s.worktreeIdentityEnv(ctx, workspaceID, worktreePath, "")
	for _, command := range commands {
		if ctx.Err() != nil {
			message := "teardown cancelled"
			return &message
		}
		invocation := workspace.BuildShellInvocation(command)
		cmd := proc.CommandContext(ctx, invocation.Shell, invocation.Args...)
		cmd.Dir = worktreePath
		// SanitizedShellEnv after ExternalProcessEnv: BASH_ENV would make a non-interactive bash
		// source an arbitrary file before the project command runs.
		cmd.Env = workspace.SanitizedShellEnv(home.ExternalProcessEnv(os.Environ(), map[string]string{"CI": "1"}, identityEnv))
		if out, err := cmd.CombinedOutput(); err != nil {
			message := "teardown command failed: " + command
			if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
				message += "\n" + trimmed
			}
			return &message
		}
	}
	return nil
}
