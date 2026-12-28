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
	if pathAbsent(path) {
		return nil
	}
	if repoRoot == "" {
		// A stale owned directory may no longer have a repository.
		return removeEmptyWorktreeDir(ctx, path, guard)
	}
	_, err := runGit(ctx, repoRoot, "worktree", "remove", "--", path)
	if err == nil && pathAbsent(path) {
		return nil
	}
	if err == nil {
		err = errors.New("git left the worktree directory behind")
	}

	// Git can unregister the checkout even if Windows could not delete a file.
	// Never infer deregistration from a missing .git file or a failed listing.
	listing, listErr := runGit(ctx, repoRoot, "worktree", "list", "--porcelain", "-z")
	if listErr != nil || listing == "" {
		return errors.Join(err, listErr)
	}
	for field := range strings.SplitSeq(listing, "\x00") {
		if registered, ok := strings.CutPrefix(field, "worktree "); ok && pathutil.AreEquivalent(registered, path) {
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
		if lastErr == nil || os.IsNotExist(lastErr) {
			return nil
		}
	}
	return fmt.Errorf("could not remove empty worktree directory %s: %w", path, lastErr)
}
