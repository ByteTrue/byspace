package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

// Worktree metadata, ported from utils/worktree-metadata.ts.
//
// A BySpace-owned worktree records what it was cut from, inside the worktree itself
// (`.git/byspace/worktree.json`). Keeping it with the worktree rather than in the registry means
// it survives the registry being lost, copied, or rebuilt — and it is how the daemon knows which
// base to diff against without asking the forge on every request.

// ChangeRequestLookupTarget lets a worktree find its change request again after the branch is
// renamed or the remote changes.
type ChangeRequestLookupTarget struct {
	HeadRef             string `json:"headRef"`
	HeadRepositoryOwner string `json:"headRepositoryOwner,omitempty"`
	ChangeRequestNumber int    `json:"changeRequestNumber,omitempty"`
	LocalBranchName     string `json:"localBranchName,omitempty"`
}

// WorktreeMetadata is the on-disk shape.
//
// baseRefName is the display name; baseRef is the exact ref the worktree was cut from
// ("refs/remotes/upstream/main"). Neither is required for the file to be readable: BaseRef is
// optional because the reader can fall back to the name, and refusing to read a partially
// written file would lose the base entirely.
type WorktreeMetadata struct {
	UntrustedSource           *store.UntrustedSource     `json:"untrustedSource,omitempty"`
	Version                   int                        `json:"version"`
	BaseRefName               string                     `json:"baseRefName"`
	BaseRef                   string                     `json:"baseRef,omitempty"`
	ChangeRequestLookupTarget *ChangeRequestLookupTarget `json:"changeRequestLookupTarget,omitempty"`
	// FirstAgentBranchAutoName records the pending auto-rename of a generated branch, so a
	// restart mid-flow can finish it instead of leaving the placeholder name forever.
	FirstAgentBranchAutoName *BranchAutoName `json:"firstAgentBranchAutoName,omitempty"`
}

// BranchAutoName is the pending branch rename state.
type BranchAutoName struct {
	Status                string `json:"status"` // "pending" | "applied"
	PlaceholderBranchName string `json:"placeholderBranchName,omitempty"`
	BranchName            string `json:"branchName,omitempty"`
}

// BranchNameFromRef turns a full ref into the branch name a user reads.
//
// ported from branchNameFromRef: the short "origin/x" form can only be handled for origin, because
// without the remote list "feature/x" is indistinguishable from "<remote>/x".
func BranchNameFromRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if name, ok := strings.CutPrefix(trimmed, "refs/heads/"); ok {
		return name
	}
	if remainder, ok := strings.CutPrefix(trimmed, "refs/remotes/"); ok {
		if separator := strings.Index(remainder, "/"); separator >= 0 {
			return remainder[separator+1:]
		}
		return remainder
	}
	return strings.TrimPrefix(trimmed, "origin/")
}

// NormalizeBaseRefName is the display name recorded for a worktree's base.
func NormalizeBaseRefName(input string) string {
	return BranchNameFromRef(strings.TrimSpace(input))
}

// WorktreeMetadataPath is where the metadata lives for a worktree.
//
// It goes under the git directory, not the working tree: a file in the working tree would show up
// in `git status` and in every diff.
func WorktreeMetadataPath(worktreePath string) string {
	gitDir, err := runGit(context.Background(), worktreePath, "rev-parse", "--absolute-git-dir")
	if err != nil || strings.TrimSpace(gitDir) == "" {
		return ""
	}
	return worktreeMetadataFile(gitDir)
}

func worktreeMetadataFile(gitDir string) string {
	return filepath.Join(gitDir, "byspace", "worktree.json")
}

// WriteWorktreeMetadata stores the metadata for a worktree.
func WriteWorktreeMetadata(worktreePath string, meta WorktreeMetadata) error {
	path := WorktreeMetadataPath(worktreePath)
	if path == "" {
		return fmt.Errorf("not a git worktree: %s", worktreePath)
	}
	if meta.Version == 0 {
		meta.Version = 2
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(path, append(raw, '\n'), 0o600)
}

// ReadAutomationSource distinguishes missing metadata from a damaged trust record.
// Display hints may be discarded on parse failure, execution permission may not.
func ReadAutomationSource(cwd string) (*store.UntrustedSource, error) {
	gitDir, err := runGit(context.Background(), cwd, "rev-parse", "--absolute-git-dir")
	if err != nil {
		if _, statErr := os.Lstat(filepath.Join(cwd, ".git")); os.IsNotExist(statErr) {
			return nil, nil
		}
		return nil, err
	}
	meta, err := readWorktreeMetadata(gitDir)
	if err != nil || meta == nil {
		return nil, err
	}
	if meta.UntrustedSource != nil && !meta.UntrustedSource.IsBlocked() {
		return nil, fmt.Errorf("invalid worktree automation source")
	}
	return meta.UntrustedSource, nil
}

// ReadWorktreeMetadata loads the metadata, returning nil when there is none.
//
// A malformed file reads as "no metadata" rather than an error: the worktree is still usable, and
// failing every status request because a small side file is corrupt is worse than losing the
// base-ref hint.
func ReadWorktreeMetadata(worktreePath string) *WorktreeMetadata {
	return worktreeMetadataHint(context.Background(), worktreePath)
}

func worktreeMetadataHint(ctx context.Context, worktreePath string) *WorktreeMetadata {
	gitDir, _ := runGit(ctx, worktreePath, "rev-parse", "--absolute-git-dir")
	meta, _ := readWorktreeMetadata(gitDir)
	return meta
}

func readWorktreeMetadata(gitDir string) (*WorktreeMetadata, error) {
	if gitDir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(worktreeMetadataFile(gitDir))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var meta WorktreeMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	if meta.Version != 1 && meta.Version != 2 {
		return nil, fmt.Errorf("unknown worktree metadata version %d", meta.Version)
	}
	if strings.TrimSpace(meta.BaseRefName) == "" {
		return nil, fmt.Errorf("worktree metadata has no base branch")
	}
	return &meta, nil
}

// MetadataBaseRef records an unqualified local starting branch even when an
// origin remote exists but has never been fetched. Only resolve this at creation:
// a missing explicitly selected remote ref must not redirect a later merge.
func (intent WorktreeIntent) MetadataBaseRef(ctx context.Context, cwd string) string {
	ordinaryBranch := intent.Kind == IntentBranchOff && intent.ChangeRequestNumber == 0
	inferredOrigin := intent.BaseRef == "refs/remotes/origin/"+intent.BaseBranch
	inspectLocal := ordinaryBranch && inferredOrigin
	if !inspectLocal {
		return intent.BaseRef
	}
	local := "refs/heads/" + intent.BaseBranch
	tag := "refs/tags/" + intent.BaseBranch
	refs, err := runGit(ctx, cwd, "for-each-ref", "--format=%(refname)", local, intent.BaseRef, tag)
	onlyLocal := err == nil && refs == local
	if onlyLocal {
		return local
	}
	return intent.BaseRef
}

func recordedWorktreeBase(ctx context.Context, cwd string, meta *WorktreeMetadata) string {
	ref := meta.BaseRef
	if ref == "" {
		// A v2 existing-branch checkout records the initial branch for display,
		// never a comparison base. That remains true after a switch or rename.
		displayOnly := meta.Version == 2 && meta.ChangeRequestLookupTarget == nil
		if displayOnly {
			return ""
		}
		// A PR checkout records the base branch name, not an exact ref.
		// Keep the remote comparison when origin has that branch, including
		// when the local branch has not yet caught up.
		if meta.ChangeRequestLookupTarget != nil {
			remote := "refs/remotes/origin/" + meta.BaseRefName
			if _, err := runGit(ctx, cwd, "show-ref", "--verify", "--quiet", remote); err == nil {
				return remote
			}
		}
		return meta.BaseRefName
	}
	// Older worktrees use an origin ref for local-only repositories. Use the
	// recorded local name only when this repository has no origin remote.
	if strings.HasPrefix(ref, "refs/remotes/origin/") {
		if remotes, err := runGit(ctx, cwd, "remote"); err == nil {
			if !slices.Contains(strings.Split(remotes, "\n"), "origin") {
				return "refs/heads/" + strings.TrimPrefix(ref, "refs/remotes/origin/")
			}
		}
	}
	return ref
}
