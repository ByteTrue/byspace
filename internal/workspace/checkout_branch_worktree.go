package workspace

import (
	"context"
	"errors"
	"fmt"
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
			ref, track, err := remoteCheckoutStart(ctx, root, branch)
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

func remoteCheckoutStart(ctx context.Context, cwd, branch string) (string, string, error) {
	remotes, err := runGit(ctx, cwd, "remote")
	if err != nil {
		return "", "", err
	}
	remoteNames := strings.Fields(remotes)
	originRef := "refs/remotes/origin/" + branch
	var fetchErr error
	for _, name := range remoteNames {
		if name != "origin" {
			continue
		}
		// Fetch only this branch, without touching local heads or applying the
		// repository's fetch refspecs to a branch checkout.
		_, fetchErr = runGit(ctx, cwd, "fetch", "--no-tags", "--no-prune", "--no-prune-tags",
			"--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", "origin",
			"refs/heads/"+branch+":"+originRef)
		if fetchErr == nil {
			return originRef, "--no-track", nil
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
