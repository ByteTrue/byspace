package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

var errArchiveNeedsConfirmation = errors.New("worktree contains uncommitted changes; confirm removal or use --force")

// Inspect the managed root, not a possibly nested workspace cwd. A sibling that
// stays active prevents disposal, so its uncommitted edits are not at risk.
func (s *Server) checkArchiveChanges(ctx context.Context, path string, ids []string) error {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), path)
	if !ownership.Owned || !workspace.IsWorktreeCheckoutPresent(ownership.Path) {
		return nil
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return err
	}
	others := slices.DeleteFunc(records, func(rec store.WorkspaceRecord) bool { return slices.Contains(ids, rec.WorkspaceID) })
	if worktreeStillReferenced(others, ownership.Path) {
		return nil
	}
	changes, err := workspace.Git(ctx, ownership.Path, "status", "--porcelain=v1", "--untracked-files=normal", "--ignore-submodules=none")
	if err != nil {
		return fmt.Errorf("cannot check worktree before archive: %w", err)
	}
	if changes != "" {
		return errArchiveNeedsConfirmation
	}
	return nil
}

func (s *Server) archiveWorkspaces(ctx context.Context, ids []string, now string) (*directoryLeftBehind, error) {
	result := s.reserveWorkspaceOperation(ctx, archiveOperation, ids, false, now, "")()
	return result.left, result.err
}

// archiveWithConfirmation archives workspace records and then deletes the BySpace-owned worktree behind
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
func (s *Server) archiveWithConfirmation(ctx context.Context, ids []string, now string, force bool, requestID string) (*directoryLeftBehind, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) > 0 && !force {
		if rec, ok := s.workspaceRecord(ids[0]); ok && rec.ArchivedAt == nil {
			if err := s.checkArchiveChanges(ctx, rec.Cwd, ids); err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Native and local archive must agree. Once native archival starts, finish
	// recording its exact stamp so an Undo can restore just those sessions.
	commitCtx := context.WithoutCancel(ctx)
	// Native archival is the fallible remote phase. Finish it for every workspace before
	// mutating any local records, so a later failure cannot leave a half-archived batch.
	native := s.newNativeArchiveBatch()
	for _, id := range ids {
		rec, ok := s.workspaceRecord(id)
		if !ok || rec.ArchivedAt != nil {
			continue
		}
		if err := s.archiveWorkspaceAgentsNative(commitCtx, id, native); err != nil {
			return nil, errors.Join(err, native.restoreAll(commitCtx))
		}
	}
	var shutdownErr error
	archived := make([]store.WorkspaceRecord, 0, len(ids))
	for _, id := range ids {
		rec, ok := s.workspaceRecord(id)
		if !ok || rec.ArchivedAt != nil {
			continue
		}
		localErr := s.teardownArchivedWorkspaceLocal(id, now)
		if isAgentArchivePersistenceError(localErr) {
			return nil, errors.Join(localErr, native.restoreActive(commitCtx))
		}
		shutdownErr = errors.Join(shutdownErr, localErr)
		// A workspace opened directly at a nested cwd may have the cwd
		// itself recorded as the main repo. Capture the actual backing before
		// removing it, including for siblings in a worktree-scoped archive.
		var root, repo string
		if owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd); owned.Owned && workspace.IsWorktreeCheckoutPresent(owned.Path) {
			root = owned.Path
			repo = workspace.WorktreeMainRepoRoot(commitCtx, root)
		}
		saved, err := s.store.ArchiveWorkspaceForRequest(id, now, requestID, root, repo)
		if err != nil {
			return nil, errors.Join(err, native.restoreActive(commitCtx))
		}
		if saved == nil {
			continue
		}
		rec = *saved
		if prj, ok := s.projectForWorkspace(rec.ProjectID); ok {
			s.broadcastWorkspaceUpsert(rec, prj)
		}
		if err := s.releaseArchivedWorkspaceObservation(commitCtx, id); err != nil {
			return nil, errors.Join(err, native.restoreActive(commitCtx))
		}
		archived = append(archived, rec)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(archived) == 0 {
		return nil, nil
	}
	// Trust belongs to the checkout: a second workspace must not authorize a
	// blocked change request's teardown, even when the user confirmed deletion.
	target := archived[0]
	for _, rec := range archived {
		if rec.UntrustedSource.IsBlocked() {
			target = rec
			break
		}
	}
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, native.restoreActive(commitCtx))
		if owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), target.Cwd); owned.Owned {
			return &directoryLeftBehind{Path: owned.Path, Reason: shutdownErr.Error()}, nil
		}
		return nil, shutdownErr
	}
	if err := native.restoreActive(commitCtx); err != nil {
		return nil, err
	}
	left := s.removeArchivedWorktree(ctx, target, force)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return left, nil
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

type directoryLeftBehind struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type worktreeCleanupTarget struct {
	path     string
	repoRoot string
}

// removeArchivedWorktree performs one-time archive preparation, then deletes an immutable target.
func (s *Server) removeArchivedWorktree(ctx context.Context, rec store.WorkspaceRecord, force bool) *directoryLeftBehind {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
	if !ownership.Owned {
		if !rec.IsBySpaceOwnedWorktree {
			return nil
		}
		message := "refusing to remove worktree outside BySpace management: " + filepath.Clean(rec.Cwd)
		return &directoryLeftBehind{Path: rec.Cwd, Reason: message}
	}
	target := worktreeCleanupTarget{
		path: filepath.Clean(ownership.Path),
	}
	if err := s.checkWorktreeCleanupTarget(target); err != nil {
		if errors.Is(err, errWorktreeStillReferenced) {
			return nil
		}
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}

	resume, err := s.pauseCheckoutProbes(ctx, target.path)
	defer resume()
	if err != nil {
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}

	if !rec.UntrustedSource.IsBlocked() {
		if message := s.runWorktreeTeardownCommands(ctx, target.path, rec.WorkspaceID); message != nil {
			return &directoryLeftBehind{Path: target.path, Reason: *message}
		}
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
	deleteErr := s.withWorktreeLifecycle(target.path, func() error {
		if !force {
			if err := s.checkArchiveChanges(ctx, target.path, nil); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Never release the checkout to recovery half way through removal.
		return s.deleteWorktreeCleanupTarget(context.WithoutCancel(ctx), target)
	})
	if deleteErr != nil && !errors.Is(deleteErr, errWorktreeStillReferenced) {
		return &directoryLeftBehind{Path: target.path, Reason: deleteErr.Error()}
	}
	return nil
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
