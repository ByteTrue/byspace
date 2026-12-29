package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
)

// RemoveCleanWorktree lets Git enforce locks and reject changes, including
// non-ignored files created after archive checked the checkout.
func RemoveCleanWorktree(ctx context.Context, repoRoot, path string, guard func() error) error {
	if err := guard(); err != nil {
		return err
	}
	if repoRoot == "" {
		// A stale owned directory may no longer have a repository.
		return removeEmptyWorktreeDir(ctx, path, guard)
	}
	// Git runs its own status check. A repository that hides untracked files
	// from status must still protect new work between preflight and removal.
	_, err := runGit(ctx, repoRoot, "-c", "status.showUntrackedFiles=normal", "worktree", "remove", "--", path)
	return finishWorktreeRemoval(ctx, repoRoot, path, guard, err)
}

// RemoveReviewedWorktree honors Git locks even when the user explicitly
// approved discarding edits. Only retry rmdir on the same empty directory.
func RemoveReviewedWorktree(ctx context.Context, repoRoot, path string, discard bool, review, guard func() error) error {
	if repoRoot == "" {
		return errors.New("cannot identify the reviewed repository")
	}
	before, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if err := guard(); err != nil {
		return err
	}
	if err := review(); err != nil {
		return err
	}
	args := []string{"-c", "status.showUntrackedFiles=normal", "worktree", "remove"}
	if discard {
		args = append(args, "--force")
	}
	_, err = runGit(ctx, repoRoot, append(args, "--", path)...)
	return finishWorktreeRemoval(ctx, repoRoot, path, func() error {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !os.SameFile(before, info) {
			return errors.New("reviewed Worktree directory changed")
		}
		return guard()
	}, err)
}

func finishWorktreeRemoval(ctx context.Context, repoRoot, path string, guard func() error, err error) error {
	removed := err == nil && pathAbsent(path)
	if removed {
		return nil
	}
	if err == nil {
		err = errors.New("git left the worktree directory behind")
	}

	// Git can unregister the checkout even if Windows could not delete a file.
	// Never infer deregistration from a missing .git file or a failed listing.
	listing, listErr := runGit(ctx, repoRoot, "worktree", "list", "--porcelain", "-z")
	unknownRegistration := listErr != nil || listing == ""
	if unknownRegistration {
		return errors.Join(err, listErr)
	}
	for field := range strings.SplitSeq(listing, "\x00") {
		registered, ok := strings.CutPrefix(field, "worktree ")
		if !ok {
			continue
		}
		if pathutil.AreEquivalent(registered, path) {
			return err
		}
	}
	if cleanupErr := removeEmptyWorktreeDir(ctx, path, guard); cleanupErr != nil {
		return errors.Join(err, cleanupErr)
	}
	return nil
}

// Use rmdir even after the emptiness check. A file may replace the directory
// between attempts, and os.Remove would unlink it.
func removeEmptyWorktreeDir(ctx context.Context, path string, guard func() error) error {
	var lastErr error
	for _, delay := range worktreeRemovalDelays() {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		if err := guard(); err != nil {
			return err
		}
		entries, err := os.ReadDir(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(entries) != 0 {
			return fmt.Errorf("retaining nonempty worktree directory %s", path)
		}
		lastErr = syscall.Rmdir(path)
		gone := lastErr == nil || os.IsNotExist(lastErr)
		if gone {
			return nil
		}
	}
	return fmt.Errorf("could not remove empty worktree directory %s: %w", path, lastErr)
}
