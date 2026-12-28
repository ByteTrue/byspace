package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

type agentWorktreeLaunch struct {
	repo, path     string
	newBranch      string
	startHead      string
	startRef       string
	gitFile        os.FileInfo
	workspace      store.WorkspaceRecord
	checkoutBranch bool
}

func agentWorktreePlan(req *agentWorktreeRequest, name string) (workspace.WorktreeIntent, string, error) {
	plan := workspace.WorktreeIntent{Kind: workspace.IntentBranchOff}
	// The structured intent wins when a caller supplies both forms.
	if req == nil || strings.TrimSpace(req.Mode) == "" {
		slug := workspace.NormalizeWorktreeSlug(name)
		if slug == "" {
			return plan, "", errors.New("worktree name has no usable characters")
		}
		return plan, slug, nil
	}
	switch req.Mode {
	case "branch-off":
		plan.BranchName = strings.TrimSpace(req.NewBranch)
		if plan.BranchName == "" {
			return plan, "", errors.New("branch-off needs a new branch name")
		}
		plan.BaseBranch = strings.TrimSpace(req.Base)
	case "checkout-branch":
		plan.Kind = workspace.IntentCheckoutBranch
		plan.BranchName = strings.TrimSpace(req.Branch)
		if plan.BranchName == "" {
			return plan, "", errors.New("checkout-branch needs a branch")
		}
	case "checkout-pr":
		if req.PrNumber <= 0 {
			return plan, "", errors.New("checkout-pr needs a pull request number")
		}
		plan.BaseBranch = fmt.Sprintf("refs/pull/%d/head", req.PrNumber)
	default:
		return plan, "", fmt.Errorf("unknown worktree mode %q", req.Mode)
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = workspace.NormalizeWorktreeSlug(plan.BranchName)
	}
	if slug == "" {
		slug = fmt.Sprintf("pr-%d", req.PrNumber)
	}
	return plan, slug, nil
}

func (s *Server) createAgentWorktree(ctx context.Context, repo string, req *agentWorktreeRequest, name string) (*agentWorktreeLaunch, error) {
	if repo == "" {
		return nil, errors.New("no directory to branch from")
	}
	plan, slug, err := agentWorktreePlan(req, name)
	if err != nil {
		return nil, err
	}
	project, err := s.ensureProjectForWorktreeSource(repo, "")
	if err != nil {
		return nil, err
	}
	path, _, err := workspace.WorktreePath(ctx, repo, s.worktreesBaseDir(), slug)
	if err != nil {
		return nil, err
	}
	unlock := s.lockWorktreeLifecycle(path)
	defer unlock()
	if plan.Kind == workspace.IntentCheckoutBranch && slices.Contains(s.occupiedBranchesForCwd(ctx, repo), plan.BranchName) {
		return nil, fmt.Errorf("Branch %q is already occupied by another workspace or worktree.", plan.BranchName)
	}
	// Git accepts an existing empty directory. It would not be ours to remove.
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("worktree path already exists: %s", path)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err := s.checkWorktreeTarget(path, createWorktreeTarget); err != nil {
		return nil, err
	}
	launch := &agentWorktreeLaunch{repo: repo}
	if plan.Kind == workspace.IntentBranchOff {
		base := plan.BaseBranch
		if base == "" {
			base = "HEAD"
		}
		// Capture before add: a post-checkout hook could already move the new branch.
		launch.startHead, err = workspace.Git(ctx, repo, "rev-parse", "--verify", "--end-of-options", base+"^{commit}")
		if err != nil {
			return nil, err
		}
	}
	created, branch, err := workspace.CreateWorktreeFromIntent(ctx, repo, s.worktreesBaseDir(), plan, slug)
	if err != nil {
		return nil, err
	}
	launch.path = created
	verifiedBranch := ""
	switch plan.Kind {
	case workspace.IntentBranchOff:
		launch.newBranch = branch
		launch.startRef = "refs/heads/" + branch
	case workspace.IntentCheckoutBranch:
		verifiedBranch = branch
		launch.checkoutBranch = true
		launch.startRef = "refs/heads/" + branch
		launch.startHead, err = workspace.VerifyWorktreeBranch(ctx, created, branch)
		if err != nil {
			return nil, err
		}
	default:
		launch.startRef, _ = workspace.Git(ctx, created, "rev-parse", "--symbolic-full-name", "HEAD")
		launch.startHead, _ = workspace.Git(ctx, created, "rev-parse", "HEAD")
	}
	launch.gitFile, _ = os.Lstat(filepath.Join(created, ".git"))
	var source *store.UntrustedSource
	if req != nil && req.Mode == "checkout-pr" {
		// This path branches from a local pull ref without asking the forge.
		plan.Forge = workspace.DetectForge(ctx, repo)
		plan.ChangeRequestNumber = req.PrNumber
		plan.UnverifiedHead = true
		source = changeRequestSource(plan, store.NewWorkspaceID())
		if err := s.writeCreatedWorktreeMetadata(created, plan, branch, source.CheckoutID); err != nil {
			return launch, err
		}
	}
	launch.workspace, err = s.registerAgentWorktreeWorkspace(ctx, project, created, verifiedBranch, source)
	return launch, err
}

// A rejected prompt can arrive after the workspace became visible. Only undo this
// launch's own unchanged checkout. Archive cleanup can force-delete user files.
func (s *Server) rollbackAgentWorktree(ctx context.Context, launch *agentWorktreeLaunch) error {
	unlock := s.lockWorktreeLifecycle(launch.path)
	defer unlock()
	if launch.checkoutBranch {
		return workspace.WithCheckoutMutation(ctx, launch.repo, func() error {
			return s.rollbackAgentWorktreeLocked(ctx, launch)
		})
	}
	return s.rollbackAgentWorktreeLocked(ctx, launch)
}

func (s *Server) rollbackAgentWorktreeLocked(ctx context.Context, launch *agentWorktreeLaunch) error {
	id := launch.workspace.WorkspaceID
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return err
	}
	if id != "" {
		idx := slices.IndexFunc(records, func(ws store.WorkspaceRecord) bool { return ws.WorkspaceID == id })
		if idx < 0 || records[idx].ArchivedAt != nil || !records[idx].IsBySpaceOwnedWorktree || !pathutil.AreEquivalent(records[idx].Cwd, launch.path) {
			return errors.New("workspace changed during launch")
		}
		records = slices.Delete(records, idx, idx+1)
		agents, err := s.store.ListByWorkspace(id)
		if err != nil || len(agents) != 0 {
			return errWorktreeStillReferenced
		}
	}
	if worktreeStillReferenced(records, launch.path) {
		return errWorktreeStillReferenced
	}
	gitFile, err := os.Lstat(filepath.Join(launch.path, ".git"))
	if err != nil || launch.gitFile == nil || !os.SameFile(launch.gitFile, gitFile) {
		return errors.New("worktree replaced during launch")
	}
	head, err := workspace.Git(ctx, launch.path, "rev-parse", "HEAD")
	if err != nil || head == "" || head != launch.startHead {
		return errors.New("worktree HEAD changed during launch")
	}
	ref, err := workspace.Git(ctx, launch.path, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil || ref == "" || ref != launch.startRef {
		return errors.New("worktree branch changed during launch")
	}
	status, err := workspace.Git(ctx, launch.path, "status", "--porcelain", "--ignored", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil || status != "" {
		return errors.New("worktree may contain local changes")
	}
	if id != "" {
		archived, err := s.store.ArchiveWorkspace(id, time.Now().UTC().Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		if archived == nil {
			return errors.New("workspace disappeared during rollback")
		}
		s.broadcastWorkspaceUpsert(*archived, store.ProjectRecord{ProjectID: archived.ProjectID})
		if err := s.releaseArchivedWorkspaceObservation(ctx, id); err != nil {
			return err
		}
	}
	if _, err := workspace.Git(ctx, launch.repo, "worktree", "remove", "--", launch.path); err != nil {
		return err
	}
	if launch.newBranch == "" {
		return nil
	}
	// update-ref compares the original commit atomically but allows deleting a
	// branch checked out elsewhere. A second checkout now owns that ref.
	worktrees, err := workspace.ListWorktrees(ctx, launch.repo)
	if err != nil {
		return err
	}
	for _, wt := range worktrees {
		if wt.Branch == launch.newBranch {
			return fmt.Errorf("branch %q is now in use at %s", launch.newBranch, wt.WorktreePath)
		}
	}
	_, err = workspace.Git(ctx, launch.repo, "update-ref", "--no-deref", "-d", "refs/heads/"+launch.newBranch, launch.startHead)
	return err
}
