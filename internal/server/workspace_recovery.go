package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// Workspace recovery: deciding what can be done for an archived workspace, and doing it.
//
// Ported from workspace-recovery-service.ts. An archived workspace is not simply "unarchived":
// a worktree whose directory was deleted comes back only by recreating the checkout from the
// branch and source repository recorded on the record. The client decides which word to put on
// the button from `action`, and refuses to offer recovery at all for an action it does not know
// (`getSupportedRecovery` accepts only "restore" and "unarchive"), so the action must be one of
// those two or the recovery UI never renders.
const (
	recoveryActionUnarchive = "unarchive"
	recoveryActionRestore   = "restore"
)

// RecoveryUnavailable describes why nothing can be done. The message is shown to the user as-is,
// so it names what is missing rather than what the daemon failed to do.
type recoveryUnavailable struct {
	Reason                 string
	Message                string
	ConflictingWorkspaceID string
}

func unavailable(reason, message string) *recoveryUnavailable {
	return &recoveryUnavailable{Reason: reason, Message: message}
}

func unavailableWithConflict(conflict *store.WorkspaceConflictError) *recoveryUnavailable {
	return &recoveryUnavailable{
		Reason:                 conflict.Code,
		Message:                conflict.Message,
		ConflictingWorkspaceID: conflict.ExistingWorkspaceID,
	}
}

// isDirectory reports whether path exists and is a directory.
func isDirectory(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// resolveWorkspaceRecovery inspects an archived workspace and reports what the user can do.
//
// The order of the checks is the contract: a workspace that is not archived has no recovery to
// offer, and a missing directory means something different for a worktree (recreatable) than for
// a plain checkout (gone for good).
func (s *Server) resolveWorkspaceRecovery(workspaceID string) (map[string]any, *recoveryUnavailable) {
	return s.resolveWorkspaceRecoveryWithContext(context.Background(), workspaceID)
}

func (s *Server) resolveWorkspaceRecoveryWithContext(ctx context.Context, workspaceID string) (map[string]any, *recoveryUnavailable) {
	rec, ok := s.workspaceRecord(workspaceID)
	if !ok {
		return nil, unavailable("workspace_not_found",
			"This workspace is no longer known to the host.")
	}
	if rec.ArchivedAt == nil {
		return nil, unavailable("workspace_not_archived",
			"This workspace is not archived, but it is unavailable from the host.")
	}
	prj, prjOK := s.projectForWorkspace(rec.ProjectID)
	sharedRun := rec.IsProjectlessScheduledRun()
	if !prjOK && !rec.IsManagedDirectory() && !sharedRun {
		return nil, unavailable("project_not_found",
			"The project for this archived workspace no longer exists.")
	}

	// A replacement at the old path cannot identify a detached checkout.
	missingBranch := rec.Branch == nil || strings.TrimSpace(*rec.Branch) == ""
	if rec.Kind == "worktree" && !rec.IsManagedDirectory() && !rec.IsScheduledLocalRun() && missingBranch {
		return nil, unavailable("worktree_branch_missing",
			"The archived worktree has no branch recorded, so it cannot be restored.")
	}
	action := recoveryActionRestore
	if sharedRun {
		if err := s.store.CheckSharedRunDirectory(rec); err != nil {
			return nil, unavailable("workspace_directory_missing", err.Error())
		}
		action = recoveryActionUnarchive
	} else if rec.IsManagedDirectory() {
		var err error
		action, err = s.managedRecoveryAction(rec, false)
		if err != nil {
			return nil, unavailable("workspace_directory_missing", err.Error())
		}
	} else if isDirectory(rec.Cwd) {
		action = recoveryActionUnarchive
	}
	if conflict, err := s.workspaceRecoveryConflict(ctx, rec, prj); err != nil {
		return nil, unavailable("workspace_conflict_check_failed", err.Error())
	} else if conflict != nil {
		return nil, unavailableWithConflict(conflict)
	}

	if action == recoveryActionRestore && !rec.IsManagedDirectory() {
		if rec.IsScheduledLocalRun() || rec.Kind != "worktree" {
			return nil, unavailable("workspace_directory_missing",
				"The archived workspace directory no longer exists and cannot be recreated.")
		}
		// Records without a persisted main repository root fall back to the project root, which is
		// correct for every checkout that is not itself the worktree.
		sourceRepoRoot := ""
		if rec.MainRepoRoot != nil {
			sourceRepoRoot = strings.TrimSpace(*rec.MainRepoRoot)
		}
		if sourceRepoRoot == "" {
			sourceRepoRoot = strings.TrimSpace(prj.RootPath)
		}
		if !isDirectory(sourceRepoRoot) {
			return nil, unavailable("project_directory_missing",
				"The source repository needed to restore this worktree no longer exists.")
		}
	}

	if rec.IsManagedDirectory() && action == recoveryActionRestore {
		rec.Branch = nil
	}
	return map[string]any{
		"kind":          "recoverable",
		"workspaceId":   rec.WorkspaceID,
		"workspaceName": workspaceDisplayName(rec),
		"action":        action,
		// The wire schema declares `branch` as `string | null`, so a *string must not reach
		// json.Marshal — the client would read an object and drop the whole state.
		"branch": nullableStringValue(rec.Branch),
	}, nil
}

var managedAllocationName = regexp.MustCompile(`^wks_[0-9a-f]{16}$`)

// Only a standalone allocation can be recreated. Pin the real parent before
// claiming a fresh leaf so replacement links cannot redirect creation.
func (s *Server) managedRecoveryAction(rec store.WorkspaceRecord, create bool) (string, error) {
	name := filepath.Base(rec.Cwd)
	standalone := !rec.IsScheduledLocalRun() && !rec.IsBySpaceOwnedWorktree
	matchesAllocation := managedAllocationName.MatchString(name) && name == rec.WorkspaceID
	expected := filepath.Join(s.homeDir, "workspaces", name)
	if !standalone || !matchesAllocation || rec.Cwd != expected {
		return "", fmt.Errorf("Cannot verify the managed workspace directory.")
	}
	root, err := os.OpenRoot(s.homeDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	parent, err := root.Lstat("workspaces")
	if os.IsNotExist(err) {
		if !create {
			return recoveryActionRestore, nil
		}
		if err := root.Mkdir("workspaces", 0o700); err != nil {
			return "", err
		}
		parent, err = root.Lstat("workspaces")
	}
	if err != nil || !parent.IsDir() {
		return "", fmt.Errorf("Cannot verify the managed workspace root.")
	}
	dirs, err := root.OpenRoot("workspaces")
	if err != nil {
		return "", err
	}
	defer dirs.Close()
	opened, err := dirs.Stat(".")
	if err != nil || !os.SameFile(parent, opened) {
		return "", fmt.Errorf("The managed workspace root changed.")
	}
	if create {
		if err := dirs.Mkdir(name, 0o700); err != nil {
			return "", err
		}
	}
	leaf, err := dirs.Lstat(name)
	if !create && os.IsNotExist(err) {
		return recoveryActionRestore, nil
	}
	if err != nil || !leaf.IsDir() {
		return "", fmt.Errorf("The managed workspace path is occupied.")
	}
	current, err := os.Lstat(rec.Cwd)
	if err != nil || !os.SameFile(leaf, current) {
		return "", fmt.Errorf("The managed workspace directory changed.")
	}
	return recoveryActionUnarchive, nil
}

// nullableStringValue renders an optional string for the wire: either the value or an explicit
// null, which is what the protocol's `string | null` fields accept.
func nullableStringValue(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// workspaceDisplayName names a recoverable workspace directly from its branch or derived name.
func workspaceDisplayName(rec store.WorkspaceRecord) string {
	if rec.Branch != nil && strings.TrimSpace(*rec.Branch) != "" && !strings.EqualFold(strings.TrimSpace(*rec.Branch), "HEAD") {
		return strings.TrimSpace(*rec.Branch)
	}
	return rec.DisplayName
}

func (s *Server) workspaceRecoveryConflict(ctx context.Context, rec store.WorkspaceRecord, prj store.ProjectRecord) (*store.WorkspaceConflictError, error) {
	branch := ""
	if rec.Branch != nil {
		branch = strings.TrimSpace(*rec.Branch)
	}
	if !rec.IsUnversionedProjectlessDirectory() && isDirectory(rec.Cwd) {
		if current, err := workspace.BranchName(ctx, rec.Cwd); err == nil {
			if trimmed := strings.TrimSpace(current); trimmed != "" && trimmed != "HEAD" {
				branch = trimmed
			}
		}
	}
	repoRootFallback := strings.TrimSpace(prj.RootPath)
	if rec.MainRepoRoot != nil && strings.TrimSpace(*rec.MainRepoRoot) != "" {
		repoRootFallback = strings.TrimSpace(*rec.MainRepoRoot)
	}
	return s.store.FindActiveWorkspaceConflict(rec.Cwd, rec.ProjectID, prj.Kind, branch, repoRootFallback, rec.WorkspaceID)
}

var errRecoveryActionChanged = errors.New("The workspace directory changed. Review recovery again.")

// restoreWorkspace brings an archived workspace back, recreating a deleted worktree first.
func (s *Server) restoreWorkspace(ctx context.Context, workspaceID string) error {
	return s.recoverArchivedWorkspace(ctx, workspaceID, "", "")
}

func (s *Server) recoverArchivedWorkspace(ctx context.Context, workspaceID, archiveRequestID, expectedAction string) error {
	undo := archiveRequestID != ""
	if undo {
		if rec, ok := s.workspaceRecord(workspaceID); ok {
			if rec.ArchivedAt == nil {
				return nil
			}
			if rec.ArchiveRequestID != archiveRequestID {
				return errStaleArchiveUndo
			}
		}
	}
	state, refusal := s.resolveWorkspaceRecoveryWithContext(ctx, workspaceID)
	if refusal != nil {
		if refusal.ConflictingWorkspaceID != "" {
			return &store.WorkspaceConflictError{
				Code:                refusal.Reason,
				ExistingWorkspaceID: refusal.ConflictingWorkspaceID,
				Message:             refusal.Message,
			}
		}
		return fmt.Errorf("%s", refusal.Message)
	}
	rec, ok := s.workspaceRecord(workspaceID)
	if !ok {
		return fmt.Errorf("Workspace not found: %s", workspaceID)
	}
	prj, prjOK := s.projectForWorkspace(rec.ProjectID)
	sharedRun := rec.IsProjectlessScheduledRun()
	if !prjOK && !rec.IsManagedDirectory() && !sharedRun {
		return fmt.Errorf("The project for this archived workspace no longer exists.")
	}
	// Unarchive never authorizes creating an empty replacement. Check the
	// action shown to the user even when this request waited behind an archive.
	if !undo && expectedAction != "" && state["action"] != expectedAction {
		return errRecoveryActionChanged
	}
	if rec.IsManagedDirectory() && state["action"] == recoveryActionRestore && expectedAction != recoveryActionRestore {
		return fmt.Errorf("Confirm Restore to recreate the missing workspace directory. Deleted files cannot be recovered.")
	}
	return s.withWorktreeLifecycle(rec.Cwd, func() error {
		if conflict, err := s.workspaceRecoveryConflict(ctx, rec, prj); err != nil {
			return err
		} else if conflict != nil {
			return conflict
		}
		if sharedRun {
			if err := s.store.CheckSharedRunDirectory(rec); err != nil {
				return err
			}
		} else if rec.IsManagedDirectory() {
			action, err := s.managedRecoveryAction(rec, state["action"] == recoveryActionRestore)
			if err != nil {
				return err
			}
			if action != recoveryActionUnarchive {
				return errRecoveryActionChanged
			}
			if state["action"] == recoveryActionRestore {
				rec.Kind, rec.Branch, rec.WorktreeRoot, rec.MainRepoRoot = "directory", nil, nil, nil
			}
		} else if state["action"] == recoveryActionRestore {
			if err := s.recreateArchivedWorktree(ctx, rec); err != nil {
				return err
			}
		}
		if undo && rec.ArchivedAt != nil {
			if sharedRun {
				return s.undoSharedRun(ctx, rec)
			}
			if err := s.undoWorkspaceAgents(ctx, rec); err != nil {
				return err
			}
		}
		return s.unarchiveWorkspaceRecord(ctx, rec)
	})
}

func (s *Server) undoSharedRun(ctx context.Context, rec store.WorkspaceRecord) (err error) {
	// Take gates in archive order before reading native handles. A listing
	// taken before the wait can be stale and silently omit unreadable records.
	ids := slices.Clone(rec.RunArchiveAgentIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		defer s.beginLifecycleMutation(id)()
	}
	if err := s.store.CheckSharedRunDirectory(rec); err != nil {
		return err
	}
	prepared := make([]store.AgentRecord, 0, len(ids))
	for _, id := range ids {
		a, readErr := s.store.GetAgent(id)
		if readErr != nil {
			return readErr
		}
		if a == nil || !rec.ArchivedRunAgent(*a) {
			continue
		}
		if err := s.retryArchiveClose(id); err != nil {
			return err
		}
		revert, prepareErr := s.prepareAgentUnarchive(ctx, *a)
		if prepareErr != nil {
			return prepareErr
		}
		defer func() {
			if err != nil {
				err = errors.Join(err, revert())
			}
		}()
		prepared = append(prepared, *a)
	}
	next, err := s.workspaceForUnarchive(ctx, rec)
	if err != nil {
		return err
	}
	restored, active, err := s.store.UndoSharedRun(next, prepared)
	if err != nil {
		return err
	}
	s.broadcastWorkspaceRecord(context.WithoutCancel(ctx), restored)
	for _, a := range active {
		s.broadcastAgentUpdate(a)
	}
	return nil
}

func (s *Server) undoWorkspaceAgents(ctx context.Context, rec store.WorkspaceRecord) error {
	// All sessions archived by this operation share its exact stamp. A
	// History restore intentionally leaves independently archived sessions alone.
	agents, err := s.store.ListByWorkspace(rec.WorkspaceID)
	if err != nil {
		return err
	}
	for _, agent := range agents {
		if agent.ArchivedAt == nil || *agent.ArchivedAt != *rec.ArchivedAt {
			continue
		}
		if rec.IsScheduledLocalRun() && !slices.Contains(rec.RunArchiveAgentIDs, agent.ID) {
			continue
		}
		if _, err := s.unarchiveAgent(ctx, agent.ID); err != nil {
			return err
		}
	}
	return nil
}

// recreateArchivedWorktree rebuilds the checkout for an archived worktree from its branch.
//
// The directory is recreated at the path the record already names: clients hold that cwd in
// their routing state, agents keep it as their working directory, and a worktree restored at a
// new path would look like a different workspace to every one of them.
func (s *Server) recreateArchivedWorktree(ctx context.Context, rec store.WorkspaceRecord) error {
	if rec.Branch == nil || strings.TrimSpace(*rec.Branch) == "" {
		return fmt.Errorf("The archived worktree has no branch recorded, so it cannot be restored.")
	}
	branch := strings.TrimSpace(*rec.Branch)

	sourceRepoRoot := ""
	if rec.MainRepoRoot != nil {
		sourceRepoRoot = strings.TrimSpace(*rec.MainRepoRoot)
	}
	if sourceRepoRoot == "" {
		if prj, ok := s.projectForWorkspace(rec.ProjectID); ok {
			sourceRepoRoot = strings.TrimSpace(prj.RootPath)
		}
	}
	if !isDirectory(sourceRepoRoot) {
		return fmt.Errorf("The source repository needed to restore this worktree no longer exists.")
	}

	// A stale admin entry left behind by an interrupted archive makes `worktree add` refuse the
	// path it just freed. Pruning is best-effort: it fails harmlessly when there is nothing stale.
	_ = workspace.PruneWorktrees(ctx, sourceRepoRoot)

	previousWorktreePath := ""
	if rec.WorktreeRoot != nil {
		previousWorktreePath = strings.TrimSpace(*rec.WorktreeRoot)
	}
	if previousWorktreePath == "" {
		ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), rec.Cwd)
		if ownership.Owned {
			previousWorktreePath = ownership.Path
		}
	}
	if previousWorktreePath == "" {
		previousWorktreePath = rec.Cwd
	}

	slug := filepath.Base(previousWorktreePath)
	intent := workspace.WorktreeIntent{Kind: workspace.IntentCheckoutBranch, BranchName: branch}
	targetPath, _, err := workspace.CreateWorktreeFromIntent(ctx, sourceRepoRoot, s.worktreesBaseDir(), intent, slug)
	if err != nil {
		return err
	}
	// The recreated path has to be the one the record names. Anything else means the branch is
	// checked out somewhere the client is not looking, so undo it rather than half-restore.
	if !pathutil.AreEquivalent(targetPath, previousWorktreePath) {
		_ = workspace.DeleteOwnedWorktree(ctx, sourceRepoRoot, targetPath)
		return fmt.Errorf("Restored worktree landed at %s instead of %s", targetPath, previousWorktreePath)
	}
	if !isDirectory(rec.Cwd) {
		return fmt.Errorf("The working directory %s is missing from the restored checkout", rec.Cwd)
	}
	return nil
}

// unarchiveWorkspaceRecord clears the archive flag and re-reads the placement from disk.
func (s *Server) unarchiveWorkspaceRecord(ctx context.Context, rec store.WorkspaceRecord) error {
	next, err := s.workspaceForUnarchive(ctx, rec)
	if err != nil {
		return err
	}
	project, restored, err := s.store.RestoreWorkspace(next)
	if err != nil {
		return err
	}
	s.broadcastWorkspaceUpsert(restored, project)
	return nil
}

func (s *Server) workspaceForUnarchive(ctx context.Context, rec store.WorkspaceRecord) (store.WorkspaceRecord, error) {
	next, _ := reconcileWorkspacePlacement(ctx, rec)
	next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	// The recreated worktree is BySpace's again: an archive that removed it also cleared the
	// facts pointing at it, and the reconciliation above cannot recover them from a fresh clone.
	ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), next.Cwd)
	if !next.IsScheduledLocalRun() && ownership.Owned {
		next.Kind = "worktree"
		next.IsBySpaceOwnedWorktree = true
		next.WorktreeRoot = &ownership.Path
		if next.MainRepoRoot == nil {
			if repoRoot := workspace.WorktreeMainRepoRoot(ctx, ownership.Path); repoRoot != "" {
				next.MainRepoRoot = &repoRoot
			}
		}
	}
	source, err := checkoutBlock(next)
	if err != nil {
		return store.WorkspaceRecord{}, err
	}
	next.UntrustedSource = source
	return next, nil
}
