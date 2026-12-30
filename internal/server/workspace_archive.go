package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const workspaceCleanupIncomplete = "Workspace cleanup did not complete"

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
	return result.left, errors.Join(result.err, result.shutdownErr)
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
func (s *Server) archiveWithConfirmation(ctx context.Context, op *workspaceOperation, now string) workspaceOperationResult {
	ids, force, requestID := op.ids, op.force, op.archiveID
	if err := ctx.Err(); err != nil {
		return workspaceOperationResult{err: err}
	}
	if len(ids) > 0 && !force {
		if rec, ok := s.workspaceRecord(ids[0]); ok && rec.ArchivedAt == nil && !rec.IsScheduledLocalRun() {
			if err := s.checkArchiveChanges(ctx, rec.Cwd, ids); err != nil {
				if ctx.Err() != nil {
					return workspaceOperationResult{err: ctx.Err()}
				}
				return workspaceOperationResult{err: err}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return workspaceOperationResult{err: err}
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return workspaceOperationResult{err: err}
	}
	byID := make(map[string]store.WorkspaceRecord, len(records))
	for _, rec := range records {
		byID[rec.WorkspaceID] = rec
	}
	targets := make([]store.WorkspaceRecord, 0, len(ids))
	heads := make(map[string]archiveHead)
	for _, id := range ids {
		rec, ok := byID[id]
		if !ok || rec.ArchivedAt != nil {
			continue
		}
		if op.interrupted != nil && !matchesInterruptedWorkspace(*op.interrupted, rec, records) {
			return workspaceOperationResult{}
		}
		individualArchive := len(ids) == 1 && op.kind == archiveOperation
		discard := force || op.directoryToRemove != ""
		if rec.IsScheduledLocalRun() && (!individualArchive || discard) {
			return workspaceOperationResult{err: errors.New("archive a scheduled workspace individually without removing its checkout")}
		}
		delete(byID, id)
		rec.ArchiveRequestID = requestID
		targets = append(targets, rec)
	}
	if len(targets) == 0 {
		if len(ids) == 1 {
			rec, found := byID[ids[0]]
			if !found && op.kind == archiveOperation {
				return workspaceOperationResult{err: errors.New("Workspace not found: " + ids[0])}
			}
			return workspaceOperationResult{archivedAt: rec.ArchivedAt}
		}
		return workspaceOperationResult{}
	}
	// A pull may detach HEAD temporarily. Reserve the checkout before reading
	// its identity and keep it reserved until disposal finishes.
	ownedCheckout := !targets[0].IsScheduledLocalRun() && workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), targets[0].Cwd).Owned
	if op.review != "" || ownedCheckout {
		release, err := s.reserveArchiveWriters(store.ArchivePlan{Workspaces: targets})
		if err != nil {
			return workspaceOperationResult{err: err}
		}
		defer release()
	}
	for i := range targets {
		rec := &targets[i]
		// Remember the backing checkout even for nested workspace directories.
		owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
		managed := !rec.IsScheduledLocalRun() && owned.Owned && isDirectory(owned.Path)
		knownCheckout := rec.MainRepoRoot != nil || rec.Branch != nil
		verifyCheckout := managed && (knownCheckout || workspace.HasWorktreeGitEntry(owned.Path))
		if verifyCheckout {
			head, err := readArchiveHead(ctx, owned.Path)
			if err != nil {
				return workspaceOperationResult{err: fmt.Errorf("cannot verify worktree HEAD before archive: %w", err)}
			}
			repo := workspace.WorktreeMainRepoRoot(ctx, owned.Path)
			if repo == "" {
				return workspaceOperationResult{err: errors.New("cannot identify worktree repository before archive")}
			}
			rec.WorktreeRoot, rec.MainRepoRoot = &owned.Path, &repo
			rec.Kind, rec.IsBySpaceOwnedWorktree = "worktree", true
			if err := head.record(ctx, rec); err != nil {
				return workspaceOperationResult{err: err}
			}
			heads[rec.WorkspaceID] = head
		}
	}
	plan, err := s.store.PlanWorkspaceArchive(targets, nil)
	if err != nil {
		return workspaceOperationResult{err: err}
	}
	if claim := op.interrupted; claim != nil && targets[0].IsScheduledLocalRun() && !matchesInterruptedAgents(*claim, plan.Agents) {
		return workspaceOperationResult{}
	}
	var review *archiveReview
	if op.review != "" {
		review = &archiveReview{revision: op.review, discard: force, scope: s.newScopeChecker(op.scope)}
	}
	saved, err := s.commitReviewedArchive(ctx, plan, now, review)
	if err != nil {
		return workspaceOperationResult{err: err}
	}
	// Return the committed stamp even if the registry becomes unreadable during
	// cleanup. Clients interpret a rejection as permission to undo their UI change.
	result := workspaceOperationResult{
		archivedAt:       saved.Workspaces[0].ArchivedAt,
		archivedAgentIDs: make([]string, 0, len(saved.Agents)),
		shutdownErr:      saved.shutdownErr,
	}
	for _, rec := range saved.Agents {
		result.archivedAgentIDs = append(result.archivedAgentIDs, rec.ID)
	}
	slices.Sort(result.archivedAgentIDs)
	target := saved.Workspaces[0]
	for _, rec := range saved.Workspaces {
		if saved.shutdownErr == nil {
			defer s.releaseArchivedWorktreePort(rec.WorkspaceID)
		}
		s.broadcastWorkspaceRecord(context.Background(), rec)
		if err := s.releaseArchivedWorkspaceObservation(context.WithoutCancel(ctx), rec.WorkspaceID); err != nil {
			slog.Warn("workspace archived with an active checkout observer", "workspaceId", rec.WorkspaceID, "error", err)
			result.shutdownErr = errors.Join(result.shutdownErr, err)
		}
		// Trust belongs to the checkout. An unblocked sibling cannot authorize teardown.
		if rec.UntrustedSource.IsBlocked() {
			target = rec
		}
	}
	if result.shutdownErr != nil || ctx.Err() != nil {
		reason := workspaceCleanupIncomplete
		if errors.Is(result.shutdownErr, errArchivedProviderShutdown) {
			reason = "Workspace retained: provider tree still alive or exit not confirmed"
		}
		if owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), target.Cwd); owned.Owned {
			result.left = &directoryLeftBehind{Path: owned.Path, Reason: reason}
		} else if target.IsBySpaceOwnedDirectory {
			result.left = &directoryLeftBehind{Path: target.Cwd, Reason: reason}
		}
		return result
	}
	// A run owns its sessions only, even when it is the last reference.
	if target.IsScheduledLocalRun() {
		return result
	}
	cleanup := worktreeCleanupTarget{force: force, head: heads[target.WorkspaceID]}
	if review != nil {
		if !review.dispose {
			return result
		}
		cleanup.checkout = review.checkout
	}
	result.left = s.removeReviewedWorktree(ctx, target, cleanup)
	if target.IsBySpaceOwnedWorktree {
		_, statErr := os.Stat(target.Cwd)
		result.removedDirectory = os.IsNotExist(statErr)
		return result
	}
	requestedRemoval := op.directoryToRemove != "" && target.Cwd == op.directoryToRemove
	if requestedRemoval && target.IsBySpaceOwnedDirectory && result.left == nil {
		if err := s.removeArchivedDirectory(ctx, target, force); err != nil {
			result.left = &directoryLeftBehind{Path: target.Cwd, Reason: err.Error()}
		} else {
			result.removedDirectory = true
		}
	}
	return result
}

// Run inside the archive operation so a queued restore cannot pass deletion.
// Opening a directory directly also activates its workspace, but uses only the
// checkout lock. Verify the committed archive again under that same lock.
func (s *Server) removeArchivedDirectory(ctx context.Context, target store.WorkspaceRecord, force bool) error {
	return s.withWorktreeLifecycle(target.Cwd, func() error {
		records, err := s.store.ListWorkspaces()
		if err != nil {
			slog.Warn("cannot read workspace registry before directory removal", "workspaceId", target.WorkspaceID, "error", err)
			return errors.New("cannot verify workspace ownership")
		}
		owned := slices.ContainsFunc(records, func(rec store.WorkspaceRecord) bool {
			sameDirectory := rec.WorkspaceID == target.WorkspaceID && rec.Cwd == target.Cwd
			managed := rec.IsBySpaceOwnedDirectory && !rec.IsBySpaceOwnedWorktree
			sameArchive := rec.ArchivedAt != nil && *rec.ArchivedAt == *target.ArchivedAt && rec.ArchiveRequestID == target.ArchiveRequestID
			return sameDirectory && managed && sameArchive
		})
		if !owned || worktreeStillReferenced(records, target.Cwd) {
			return errors.New("workspace directory is no longer available for removal")
		}
		if err := s.checkDirectoryWriters(target.Cwd); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return errors.New(workspaceCleanupIncomplete)
		}
		info, err := os.Lstat(target.Cwd)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			slog.Warn("cannot inspect archived directory", "workspaceId", target.WorkspaceID, "error", err)
			return errors.New("cannot verify workspace directory")
		}
		if !info.IsDir() {
			return errors.New("workspace path is no longer a directory")
		}
		// The preflight emptiness check may predate a new file. Only an
		// explicitly forced request is allowed to remove contents.
		remove := os.Remove
		if force {
			remove = os.RemoveAll
		}
		if err := remove(target.Cwd); err != nil && !os.IsNotExist(err) {
			slog.Warn("could not remove archived directory", "workspaceId", target.WorkspaceID, "error", err)
			return errors.New("could not remove workspace directory")
		}
		return nil
	})
}

// adoptWorktreePlacement gives a workspace created on a BySpace worktree directory the worktree
// facts the record would have had if the worktree had been created through the worktree RPC.
//
// Without them a second workspace on the same checkout calls itself an ordinary local checkout:
// the sidebar loses the worktree badge, and archiving either workspace cannot tell that the
// directory is BySpace's to delete once both are gone.
func (s *Server) adoptWorktreePlacement(ctx context.Context, rec *store.WorkspaceRecord) error {
	if rec.IsScheduledLocalRun() || rec.IsBySpaceOwnedWorktree {
		return nil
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
			return nil
		}
	}
	rec.Kind = "worktree"
	rec.WorktreeRoot = &root
	if repoRoot := workspace.WorktreeMainRepoRoot(ctx, root); repoRoot != "" {
		rec.MainRepoRoot = &repoRoot
	}
	return s.store.UpsertWorkspace(*rec)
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

type archiveHead struct {
	commit string
	branch string
}

func readArchiveHead(ctx context.Context, path string) (archiveHead, error) {
	// Never let Git discover an enclosing repository after a checkout disappears.
	info, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || !info.Mode().IsRegular() {
		return archiveHead{}, errReviewChanged
	}
	// A stopped rebase can have a clean index and a detached intermediate HEAD.
	dir, _, err := workspace.ResolveGitDirs(ctx, path)
	if err != nil {
		return archiveHead{}, errReviewChanged
	}
	for _, marker := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Lstat(filepath.Join(dir, marker)); !os.IsNotExist(err) {
			return archiveHead{}, errors.New("finish or abort the current Git operation before archiving")
		}
	}
	// Strip only Git's line endings. Trimming a legal ref can name a different branch.
	out, err := workspace.GitRawOutput(ctx, path, "--git-dir=.git", "rev-parse", "HEAD^{commit}", "--symbolic-full-name", "HEAD")
	commit, ref, ok := strings.Cut(out, "\n")
	commit = strings.TrimSuffix(commit, "\r")
	ref = strings.TrimRight(ref, "\r\n")
	verified := err == nil && ok && commit != ""
	if !verified {
		return archiveHead{}, errReviewChanged
	}
	// Revision lookup can resolve an unborn HEAD through a different ref named
	// refs/HEAD. Check the checkout's own symbolic ref before trusting it.
	symbolic, err := workspace.GitRawOutput(ctx, path, "--git-dir=.git", "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		var exit *exec.ExitError
		detached := ref == "HEAD" && errors.As(err, &exit) && exit.ExitCode() == 1
		if detached {
			return archiveHead{commit: commit}, nil
		}
		return archiveHead{}, errReviewChanged
	}
	if strings.TrimRight(symbolic, "\r\n") != ref {
		return archiveHead{}, errReviewChanged
	}
	branch, attached := strings.CutPrefix(ref, "refs/heads/")
	// The JSON registry and recovery must agree on the exact name.
	roundTrips := attached && branch != "" && utf8.ValidString(branch) && branch == strings.TrimSpace(branch)
	if !roundTrips {
		return archiveHead{}, errReviewChanged
	}
	return archiveHead{commit: commit, branch: branch}, nil
}

// Only a live branch authorizes recovery. A detached commit supplies a label only.
func (head archiveHead) record(ctx context.Context, rec *store.WorkspaceRecord) error {
	name := head.branch
	if name != "" {
		rec.Branch = &name
	} else {
		rec.Branch = nil
		short, err := workspace.Git(ctx, *rec.WorktreeRoot, "--git-dir=.git", "rev-parse", "--short", head.commit)
		if err != nil {
			return fmt.Errorf("cannot abbreviate archived worktree HEAD: %w", err)
		}
		name = short
	}
	if !isHomeWorkspaceRecord(*rec) {
		rec.DisplayName = name
	}
	return nil
}

type worktreeCleanupTarget struct {
	head     archiveHead
	checkout string
	force    bool
	path     string
	repoRoot string
}

// removeArchivedWorktree performs one-time archive preparation, then deletes an immutable target.
func (s *Server) removeArchivedWorktree(ctx context.Context, rec store.WorkspaceRecord, force bool) *directoryLeftBehind {
	return s.removeReviewedWorktree(ctx, rec, worktreeCleanupTarget{force: force})
}

func (s *Server) removeReviewedWorktree(ctx context.Context, rec store.WorkspaceRecord, target worktreeCleanupTarget) *directoryLeftBehind {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
	if !ownership.Owned {
		if !rec.IsBySpaceOwnedWorktree {
			return nil
		}
		message := "refusing to remove worktree outside BySpace management: " + filepath.Clean(rec.Cwd)
		return &directoryLeftBehind{Path: rec.Cwd, Reason: message}
	}
	target.path = filepath.Clean(ownership.Path)
	if err := s.checkWorktreeCleanupTarget(target); err != nil {
		if errors.Is(err, errWorktreeStillReferenced) {
			return nil
		}
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}

	// A force flag does not turn an unverified directory into a checkout.
	unverifiedDiscard := target.force && target.head.commit == "" && isDirectory(target.path)
	if unverifiedDiscard {
		return &directoryLeftBehind{Path: target.path, Reason: "cannot verify worktree HEAD before removal"}
	}
	if err := target.checkRevision(ctx); err != nil {
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}
	resume, err := s.pauseCheckoutProbes(ctx, target.path)
	defer resume()
	if err != nil {
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}

	// Teardown runs at the owned root, even when the last workspace was nested.
	rec.Cwd = target.path
	source, err := checkoutBlock(rec)
	if err != nil {
		return &directoryLeftBehind{Path: target.path, Reason: err.Error()}
	}
	if source == nil {
		if message := s.runWorktreeTeardownCommands(ctx, target.path, rec.WorkspaceID); message != nil {
			return &directoryLeftBehind{Path: target.path, Reason: *message}
		}
	}

	// Without a verified HEAD only an empty stale directory may be removed.
	verifiedRepo := target.head.commit != "" && rec.MainRepoRoot != nil
	if verifiedRepo {
		target.repoRoot = filepath.Clean(*rec.MainRepoRoot)
	}
	deleteErr := s.withWorktreeLifecycle(target.path, func() error {
		if !target.force {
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

type worktreeAction string

const (
	createWorktreeTarget worktreeAction = "create"
	removeWorktreeTarget worktreeAction = "remove"
)

func (s *Server) checkWorktreeCleanupTarget(target worktreeCleanupTarget) error {
	return s.checkWorktreeTarget(target.path, removeWorktreeTarget)
}

func (s *Server) checkWorktreeTarget(path string, action worktreeAction) error {
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), path)
	if !ownership.Owned || !pathutil.AreEquivalent(ownership.Path, path) {
		return fmt.Errorf("refusing to %s worktree outside BySpace management: %s", action, path)
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return errors.New("cannot read workspaces: " + err.Error())
	}
	references := checkoutReferences(path, action)
	if anyWorkspaceReferences(records, references) {
		return errWorktreeStillReferenced
	}
	return s.checkWriters(references)
}

// Archived records no longer count as workspace references. A runtime may
// still hold the checkout during an earlier Agent or sibling workspace close.
// Do not wait here: this can run from the close callback itself.
func (s *Server) checkDirectoryWriters(path string) error {
	return s.checkWriters(checkoutReferences(path, removeWorktreeTarget))
}

func (s *Server) checkWriters(references func(string) bool) error {
	return s.checkWritersExcept(references, "", nil)
}

// Before commit the reviewed sessions still own their checkout. Only those
// exact sessions may be retired. Pending closes always block disposal.
func (s *Server) checkWritersExcept(references func(string) bool, workspaceID string, agents map[string]bool) error {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return errors.New("server is shutting down")
	}
	paths := make([]string, 0, len(s.agents)+len(s.pendingArchiveCloses))
	for id, mp := range s.agents {
		if !agents[id] && mp != nil && mp.session != nil {
			paths = append(paths, mp.recordCwd())
		}
	}
	for _, mp := range s.pendingArchiveCloses {
		paths = append(paths, mp.recordCwd())
	}
	for _, term := range s.terminals {
		if workspaceID != "" && term.WorkspaceID == workspaceID {
			continue
		}
		paths = append(paths, term.Cwd)
	}
	for _, closing := range s.pendingTerminalCloses {
		paths = append(paths, closing.session.Cwd)
	}
	s.mu.Unlock()
	for _, cwd := range paths {
		if cwd != "" && references(cwd) {
			return errors.New("an agent or terminal is still using this directory")
		}
	}
	return nil
}

func (s *Server) deleteWorktreeCleanupTarget(ctx context.Context, target worktreeCleanupTarget) error {
	deleteWorktree := s.deleteOwnedWorktree
	if deleteWorktree == nil {
		deleteWorktree = workspace.RemoveCleanWorktree
		checkRevision := target.checkout != "" || target.head.commit != ""
		if checkRevision {
			return workspace.RemoveReviewedWorktree(ctx, target.repoRoot, target.path, target.force,
				func() error { return target.checkRevision(ctx) },
				func() error { return s.checkWorktreeCleanupTarget(target) })
		}
	}
	return deleteWorktree(ctx, target.repoRoot, target.path, func() error {
		if err := target.checkRevision(ctx); err != nil {
			return err
		}
		return s.checkWorktreeCleanupTarget(target)
	})
}

// An unknown reference must prevent deletion. During creation the caller
// has already verified the destination is absent, so only matching paths block.
func checkoutReferences(path string, action worktreeAction) func(string) bool {
	root := worktreeLifecycleKey(path)
	return func(cwd string) bool {
		if pathutil.IsWithin(path, cwd) {
			return true
		}
		resolved, known := resolveLifecyclePath(cwd)
		if !known {
			return action != createWorktreeTarget
		}
		return pathutil.IsWithin(root, resolved)
	}
}

// worktreeStillReferenced reports whether an active workspace is checked out at path.
//
// The check runs over the records on disk rather than over the caller's intent: the request names
// the workspace it wants archived, and the directory only becomes garbage when nothing else (for
// example a second workspace created on the same checkout) still uses it.
func worktreeStillReferenced(records []store.WorkspaceRecord, path string) bool {
	return anyWorkspaceReferences(records, checkoutReferences(path, removeWorktreeTarget))
}

func anyWorkspaceReferences(records []store.WorkspaceRecord, references func(string) bool) bool {
	for _, rec := range records {
		if rec.ArchivedAt != nil {
			continue
		}
		if references(rec.Cwd) {
			return true
		}
		if rec.WorktreeRoot != nil && references(*rec.WorktreeRoot) {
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
	var runtimeEnv map[string]string
	if rec, ok := s.workspaceRecord(workspaceID); ok && (rec.Cwd == worktreePath ||
		(rec.WorktreeRoot != nil && *rec.WorktreeRoot == worktreePath)) {
		runtimeEnv = s.worktreePortEnv(rec)
	}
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
		cmd.Env = workspace.SanitizedShellEnv(home.ExternalProcessEnv(workspace.WithoutInheritedWorkspacePorts(os.Environ()), map[string]string{"CI": "1"}, identityEnv, runtimeEnv))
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
