package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// reconcileWorkspacePlacement refreshes a workspace record's git facts from what is actually on
// disk, and reports whether anything changed.
//
// Ported from reconcileWorkspacePlacement in workspace-registry-model.ts. Git facts belong to
// the checkout, not to the workspace identity: a user switching branches in a terminal, or a
// script turning a plain directory into a repository, otherwise leaves the record describing a
// state that no longer exists — the sidebar keeps showing the old branch and the diff panel
// keeps querying the wrong base.
func isWorktreeCheckoutMissing(rec store.WorkspaceRecord) bool {
	if !rec.IsBySpaceOwnedWorktree {
		return false
	}
	return !workspace.IsWorktreeCheckoutPresent(rec.Cwd)
}

func reconcileWorkspacePlacement(ctx context.Context, rec store.WorkspaceRecord) (store.WorkspaceRecord, bool) {
	if rec.IsUnversionedProjectlessDirectory() {
		return rec, false
	}
	if isWorktreeCheckoutMissing(rec) {
		// The worktree directory or its .git link is gone. Never let git walk up into an
		// enclosing repository (the dev home lives inside the BySpace checkout): keep the
		// worktree identity and its last known branch facts until the user archives it.
		next := rec
		changed := false
		if rec.IsBySpaceOwnedWorktree && next.Kind != "worktree" {
			next.Kind = "worktree"
			changed = true
		}
		if changed {
			next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		return next, changed
	}
	status := workspace.GetCheckoutStatus(ctx, rec.Cwd, "")

	next := rec
	changed := false

	kind := "directory"
	if status.IsGit {
		kind = "local_checkout"
		if rec.IsBySpaceOwnedWorktree {
			kind = "worktree"
		} else if _, linked := linkedWorktreeRoot(ctx, rec.Cwd); linked {
			kind = "worktree"
		}
	}
	if next.Kind != kind {
		next.Kind = kind
		changed = true
	}

	var branch *string
	if status.IsGit && status.CurrentBranch != nil && strings.TrimSpace(*status.CurrentBranch) != "" {
		b := *status.CurrentBranch
		branch = &b
	}
	if !ptrEqual(next.Branch, branch) {
		next.Branch = branch
		next.BranchAutoNameEligible = false
		changed = true
	}

	if !isHomeWorkspaceRecord(next) {
		derivedName := ""
		if branch != nil {
			derivedName = *branch
		} else if status.IsGit {
			if sha := workspace.ShortHeadSHA(ctx, rec.Cwd); sha != "" {
				derivedName = sha
			}
		} else if next.DisplayName == "" || changed {
			derivedName = store.DeriveWorkspaceDisplayName(rec.Cwd)
		}
		if derivedName != "" && next.DisplayName != derivedName {
			next.DisplayName = derivedName
			changed = true
		}
	}

	// Adopt the repository root only when the record does not already claim one: a worktree
	// record's root is the worktree itself, and overwriting it would move the checkout.
	if next.WorktreeRoot == nil && status.IsGit && status.RepoRoot != nil && *status.RepoRoot != "" {
		root := *status.RepoRoot
		next.WorktreeRoot = &root
		changed = true
	}

	if changed {
		next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return next, changed
}

// linkedWorktreeRoot distinguishes a linked worktree from a main checkout or submodule. Git's
// administrative and common directories differ only for a linked worktree; ownership is
// deliberately independent so opening an existing worktree never makes it daemon-managed.
func linkedWorktreeRoot(ctx context.Context, cwd string) (string, bool) {
	worktreeDir, commonDir, err := workspace.ResolveGitDirs(ctx, cwd)
	if err != nil || worktreeDir == commonDir {
		return "", false
	}
	return filepath.Clean(cwd), true
}

// refreshWorkspacePlacementAtCwd re-reads the git facts for every active workspace on a checkout
// and broadcasts the ones that changed.
//
// Called right after an action the daemon itself performed (switching or renaming a branch), where
// waiting for the five-minute rescan is wrong: the user just watched the branch change, and the
// workspace name is derived from that branch, so the header would keep showing the old one.
func (s *Server) refreshWorkspacePlacementAtCwd(ctx context.Context, cwd string) {
	if strings.TrimSpace(cwd) == "" || ctx.Err() != nil || s.trackerClosed() {
		return
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return
	}
	for _, rec := range records {
		if ctx.Err() != nil || s.trackerClosed() {
			return
		}
		if rec.ArchivedAt != nil || !pathutil.AreEquivalent(rec.Cwd, cwd) {
			continue
		}
		next := s.refreshWorkspacePlacement(ctx, rec)
		if next == nil {
			continue
		}
		if ctx.Err() != nil || s.trackerClosed() {
			return
		}
		s.broadcastWorkspaceRecord(s.trackerLifecycleContext(), *next)
	}
}

// Git inspection runs outside the store lock. Apply only checkout facts
// to the still-active identity, preserving concurrent metadata and edits.
func (s *Server) refreshWorkspacePlacement(ctx context.Context, rec store.WorkspaceRecord) *store.WorkspaceRecord {
	next, changed := reconcileWorkspacePlacement(ctx, rec)
	if !changed || ctx.Err() != nil || s.trackerClosed() {
		return nil
	}
	saved, err := s.store.UpdateWorkspace(rec.WorkspaceID, func(current *store.WorkspaceRecord) error {
		if current.ArchivedAt != nil || current.Cwd != rec.Cwd || current.ProjectID != rec.ProjectID ||
			current.IsBySpaceOwnedWorktree != rec.IsBySpaceOwnedWorktree || !ptrEqual(current.Branch, rec.Branch) {
			return errors.New("workspace placement changed")
		}
		current.Kind = next.Kind
		if current.DisplayName == rec.DisplayName {
			current.DisplayName = next.DisplayName
		}
		if !ptrEqual(current.Branch, next.Branch) {
			current.Branch = next.Branch
			current.BranchAutoNameEligible = false
		}
		if current.WorktreeRoot == nil {
			current.WorktreeRoot = next.WorktreeRoot
		}
		current.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return nil
	})
	if err != nil {
		return nil
	}
	return saved
}

func ptrEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// reconcileAllWorkspacePlacements refreshes every live workspace and broadcasts the changes.
//
// This is the rescan the node daemon runs on a timer (`DEFAULT_RESCAN_INTERVAL_MS`). Without it
// the only path to updated git facts is a full page reload.
func (s *Server) reconcileAllWorkspacePlacements(ctx context.Context) int {
	if ctx.Err() != nil || s.trackerClosed() {
		return 0
	}
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return 0
	}
	projects, _ := s.store.ListProjects()
	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		prjByID[prj.ProjectID] = prj
	}

	updated := 0
	for _, rec := range records {
		if ctx.Err() != nil || s.trackerClosed() {
			return updated
		}
		if rec.ArchivedAt != nil || strings.TrimSpace(rec.Cwd) == "" {
			continue
		}
		if _, statErr := os.Stat(rec.Cwd); statErr != nil {
			// The directory is gone (removed outside the app). Keep the record so the user can
			// see the workspace and archive it, but do not invent git facts for it.
			continue
		}
		if filepath.Clean(rec.Cwd) == "" {
			continue
		}
		next := s.refreshWorkspacePlacement(ctx, rec)
		if next == nil {
			continue
		}
		updated++
		if ctx.Err() != nil || s.trackerClosed() {
			return updated
		}
		prj, found := prjByID[next.ProjectID]
		visible := found || next.IsProjectlessDirectory()
		if visible {
			s.broadcastWorkspaceUpsertContext(s.trackerLifecycleContext(), *next, prj, "")
		}
	}
	return updated
}
