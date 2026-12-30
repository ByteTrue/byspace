package workspace

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// checkoutExistingBranch opens an existing local branch, or creates that exact
// branch from a verified remote ref. A successful add must attach HEAD before
// the caller can register the workspace.
func checkoutExistingBranch(ctx context.Context, repoCwd, worktreesBaseDir, slug, branch string) (string, string, error) {
	if err := ValidateBranchName(ctx, repoCwd, branch); err != nil {
		return "", "", err
	}
	root, path, _, err := worktreeLayout(ctx, repoCwd, worktreesBaseDir, slug)
	if err != nil {
		return "", "", err
	}
	err = WithCheckoutMutation(ctx, root, func() error {
		exists, err := LocalBranchExists(ctx, root, branch)
		if err != nil {
			return err
		}

		var upstream string
		args := []string{"worktree", "add", "--no-guess-remote"}
		if exists {
			if _, err := ResolveBranchRef(ctx, root, "refs/heads/"+branch); err != nil {
				return err
			}
			args = append(args, "--", path, branch)
		} else {
			scratch := "refs/byspace/worktree-fetch/" + rand.Text()
			defer removeCheckoutFetchRef(ctx, root, scratch)
			ref, trackingRef, err := remoteCheckoutStart(ctx, root, branch, scratch)
			if err != nil {
				return err
			}
			track := "--no-track"
			if ref == trackingRef {
				track = "--track"
			} else {
				upstream = trackingRef
			}
			args = append(args, "-b", branch, track, "--", path, ref)
		}
		newPath := pathAbsent(path)
		if _, err := runGit(ctx, root, args...); err != nil {
			if newPath && !pathAbsent(path) {
				return fmt.Errorf("checkout failed and may have left a partial worktree at %s: %w", path, err)
			}
			return err
		}
		// A clean detached checkout can have a commit held only by HEAD.
		// Report its location and retain it for recovery if validation fails.
		if _, err = VerifyWorktreeBranch(ctx, path, branch); err != nil {
			return err
		}
		if upstream != "" {
			_, err = runGit(ctx, path, "branch", "--set-upstream-to="+upstream, branch)
		}
		return err
	})
	if err != nil {
		return "", "", err
	}
	return path, branch, nil
}

// VerifyWorktreeBranch requires the exact local branch and a usable HEAD
// commit. A symbolic HEAD can still name an unborn branch.
func VerifyWorktreeBranch(ctx context.Context, cwd, branch string) (string, error) {
	head, err := GitRawOutput(ctx, cwd, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || trimPullLineEnding(head) != "refs/heads/"+branch {
		return "", fmt.Errorf("checkout at %s: HEAD is no longer on branch %q", cwd, branch)
	}
	commit, err := runGit(ctx, cwd, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("checkout at %s has no HEAD commit on branch %q: %w", cwd, branch, err)
	}
	return commit, nil
}

func removeCheckoutFetchRef(ctx context.Context, cwd, ref string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitPruneTimeout)
	defer cancel()
	if _, err := runGit(cleanupCtx, cwd, "update-ref", "--no-deref", "-d", ref); err != nil {
		slog.Warn("could not remove temporary checkout ref", "ref", ref, "error", err)
	}
}

func remoteCheckoutStart(ctx context.Context, cwd, branch, scratch string) (string, string, error) {
	cached, resolveErr := ResolveBranchRef(ctx, cwd, branch)
	remotes, err := runGit(ctx, cwd, "remote")
	if err != nil {
		return "", "", err
	}
	remoteNames := strings.Fields(remotes)
	var fetchErr error
	for _, name := range remoteNames {
		if name != "origin" {
			continue
		}
		// Fetch into a private ref. A user-configured remote-tracking symref
		// can otherwise redirect the fetch into an unrelated local branch.
		_, fetchErr = runGit(ctx, cwd, "fetch", "--no-tags", "--no-prune", "--no-prune-tags",
			"--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", "origin",
			"refs/heads/"+branch+":"+scratch)
		if fetchErr == nil {
			// Keep origin's fresh tip even when its tracking ref is stale.
			// Never configure an upstream through an alias or competing remotes.
			tracking := "refs/remotes/origin/" + branch
			if resolveErr == nil && cached.Ref == tracking {
				return scratch, cached.Ref, nil
			}
			if errors.Is(resolveErr, errBranchNotFound) {
				// A dangling symbolic ref is invisible to for-each-ref. Never
				// replace it or follow it into the user's branch. Create only.
				if _, aliasErr := runGit(ctx, cwd, "symbolic-ref", "--quiet", tracking); aliasErr != nil {
					if _, err := runGit(ctx, cwd, "update-ref", "--no-deref", tracking, scratch, ""); err != nil {
						return "", "", err
					}
					return scratch, tracking, nil
				}
			}
			return scratch, "", nil
		}
		break
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if resolveErr != nil {
		if fetchErr != nil {
			return "", "", errors.Join(resolveErr, fmt.Errorf("fetch from origin: %w", fetchErr))
		}
		return "", "", resolveErr
	}
	if !strings.HasPrefix(cached.Ref, "refs/remotes/") {
		return "", "", fmt.Errorf("branch %q already exists", branch)
	}
	return cached.Ref, cached.Ref, nil
}
