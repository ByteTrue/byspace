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
	if err := AssertSafeGitRef(branch, "branch"); err != nil {
		return "", "", err
	}
	root, path, _, err := worktreeLayout(ctx, repoCwd, worktreesBaseDir, slug)
	if err != nil {
		return "", "", err
	}
	err = WithCheckoutMutation(ctx, root, func() error {
		if _, err := runGit(ctx, root, "check-ref-format", "--branch", branch); err != nil {
			return err
		}
		exists, err := LocalBranchExists(ctx, root, branch)
		if err != nil {
			return err
		}

		args := []string{"worktree", "add", "--no-guess-remote"}
		if exists {
			args = append(args, "--", path, branch)
		} else {
			scratch := "refs/byspace/worktree-fetch/" + rand.Text()
			defer func() {
				cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitPruneTimeout)
				defer cancel()
				if _, err := runGit(cleanupCtx, root, "update-ref", "--no-deref", "-d", scratch); err != nil {
					slog.Warn("could not remove temporary checkout ref", "ref", scratch, "error", err)
				}
			}()
			ref, track, err := remoteCheckoutStart(ctx, root, branch, scratch)
			if err != nil {
				return err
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
		head, err := runGit(ctx, path, "symbolic-ref", "--quiet", "HEAD")
		if err == nil && head == "refs/heads/"+branch {
			return nil
		}

		verificationErr := fmt.Errorf("checkout at %s did not attach HEAD to branch %q", path, branch)
		if !newPath {
			return errors.Join(verificationErr, err)
		}
		// Leave branches in place on failure. An external Git client can use a
		// newly created branch as soon as Git publishes it.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitPruneTimeout)
		defer cancel()
		cleanupErr := RemoveCleanWorktree(cleanupCtx, root, path, func() error { return nil })
		return errors.Join(verificationErr, err, cleanupErr)
	})
	if err != nil {
		return "", "", err
	}
	return path, branch, nil
}

func remoteCheckoutStart(ctx context.Context, cwd, branch, scratch string) (string, string, error) {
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
			return scratch, "--no-track", nil
		}
		break
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	var ref string
	for _, name := range remoteNames {
		candidate := "refs/remotes/" + name + "/" + branch
		out, err := runGit(ctx, cwd, "for-each-ref", "--format=%(refname)%00%(symref)", candidate)
		if err != nil {
			return "", "", err
		}
		// Disallow symbolic aliases (for example a remote's HEAD) and prefix matches.
		if out != candidate+"\x00" {
			continue
		}
		if ref != "" {
			return "", "", fmt.Errorf("branch %q has multiple remote-tracking refs", branch)
		}
		ref = candidate
	}
	if ref != "" {
		return ref, "--track", nil
	}
	unknown := fmt.Errorf("invalid reference %q: no local branch or remote-tracking ref", branch)
	if fetchErr != nil {
		return "", "", errors.Join(unknown, fmt.Errorf("fetch from origin: %w", fetchErr))
	}
	return "", "", unknown
}
