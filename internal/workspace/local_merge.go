package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
)

type LocalMerge struct {
	Target                  string
	repo, branch, sourceRef string
}

// PlanLocalMerge resolves exact branch refs and the checkout Git assigned to the target.
func PlanLocalMerge(ctx context.Context, cwd, baseRef string, intoBase bool) (LocalMerge, error) {
	if baseRef == "" {
		baseRef = ResolveDiffBaseRef(ctx, cwd)
	}
	if err := AssertSafeGitRef(baseRef, "base branch"); err != nil {
		return LocalMerge{}, err
	}
	head, err := runGit(ctx, cwd, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return LocalMerge{}, fmt.Errorf("local merge requires a checked-out branch: %w", err)
	}
	_, repo, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return LocalMerge{}, err
	}
	base := baseRef
	switch {
	case strings.HasPrefix(base, "refs/heads/"), strings.HasPrefix(base, "refs/remotes/"):
	case strings.HasPrefix(base, "refs/"):
		return LocalMerge{}, errors.New("local merge requires a branch ref")
	default:
		base = "refs/heads/" + baseRef
		if strings.Contains(baseRef, "/") {
			remoteRef := "refs/remotes/" + baseRef
			if _, remoteErr := runGit(ctx, cwd, "show-ref", "--verify", "--", remoteRef); remoteErr == nil {
				if _, localErr := runGit(ctx, cwd, "show-ref", "--verify", "--", base); localErr == nil {
					return LocalMerge{}, errors.New("base branch is ambiguous; use a full branch ref")
				}
				base = remoteRef
			}
		}
	}
	if !intoBase {
		root, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
		if err != nil {
			return LocalMerge{}, err
		}
		if head == base {
			return LocalMerge{}, errors.New("cannot merge a branch into itself")
		}
		return LocalMerge{Target: root, repo: repo, branch: head, sourceRef: base}, nil
	}
	if name, ok := strings.CutPrefix(base, "refs/remotes/origin/"); ok {
		base = "refs/heads/" + name
	}
	if !strings.HasPrefix(base, "refs/heads/") {
		return LocalMerge{}, errors.New("select a local base branch for merge")
	}
	if head == base {
		return LocalMerge{}, errors.New("cannot merge a branch into itself")
	}
	listing, err := runGit(ctx, cwd, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return LocalMerge{}, err
	}
	var path string
	for field := range strings.SplitSeq(listing, "\x00") {
		if name, ok := strings.CutPrefix(field, "worktree "); ok {
			path = name
		}
		if field == "branch "+base {
			return LocalMerge{Target: path, repo: repo, branch: base, sourceRef: head}, nil
		}
	}
	return LocalMerge{}, fmt.Errorf("check out %s in a worktree before merging", strings.TrimPrefix(base, "refs/heads/"))
}

func (m LocalMerge) validateCheckout(ctx context.Context) error {
	gitDir, repo, err := ResolveGitDirs(ctx, m.Target)
	if err != nil {
		return err
	}
	if !pathutil.AreEquivalent(repo, m.repo) {
		return errors.New("target checkout belongs to a different repository")
	}
	root, err := runGit(ctx, m.Target, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if !pathutil.AreEquivalent(root, m.Target) {
		return errors.New("target checkout has moved")
	}
	head, err := runGit(ctx, m.Target, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return err
	}
	if head != m.branch {
		return errors.New("target branch changed before merge")
	}
	for _, name := range []string{"locked", "index.lock", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START"} {
		_, err := os.Lstat(filepath.Join(gitDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("target checkout is locked or has a Git operation in progress (%s)", name)
	}
	status, err := runGit(ctx, m.Target, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("target has uncommitted changes")
	}
	return nil
}

// Apply preflights the commit graph before touching the checkout. Git owns the actual
// worktree and ref update. If a concurrent external writer causes Git to stop mid-merge,
// report the failure and leave Git's recovery state available.
func (m LocalMerge) Apply(ctx context.Context, strategy string) error {
	unlock, err := lockMergeGateRepository(ctx, m.repo)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.validateCheckout(ctx); err != nil {
		return err
	}
	source, err := mergeGateHeadSHA(ctx, m.Target, m.sourceRef)
	if err != nil {
		return fmt.Errorf("resolve merge source: %w", err)
	}
	target, err := mergeGateHeadSHA(ctx, m.Target, m.branch)
	if err != nil {
		return err
	}
	preview, err := runGit(ctx, m.Target, "merge-tree", "--write-tree", target, source)
	if err != nil {
		var exitErr *exec.ExitError
		conflict := errors.As(err, &exitErr) && exitErr.ExitCode() == 1
		if conflict {
			return fmt.Errorf("merge conflict in %s", strings.TrimPrefix(m.branch, "refs/heads/"))
		}
		return fmt.Errorf("cannot merge cleanly into %s: %w", strings.TrimPrefix(m.branch, "refs/heads/"), err)
	}
	if err := m.validateCheckout(ctx); err != nil {
		return err
	}
	current, err := mergeGateHeadSHA(ctx, m.Target, "HEAD")
	if err != nil {
		return err
	}
	if current != target {
		return errors.New("target advanced during merge; retry")
	}
	args := []string{"merge", "--no-edit", "--no-autostash", "--no-overwrite-ignore"}
	switch strategy {
	case "", "merge":
		args = append(args, "--no-squash")
	case "squash":
		args = append(args, "--squash")
	default:
		return fmt.Errorf("unsupported local merge strategy %q", strategy)
	}
	if _, err := runGit(ctx, m.Target, append(args, source)...); err != nil {
		return err
	}
	if strategy == "squash" {
		tree, err := runGit(ctx, m.Target, "write-tree")
		if err != nil {
			return err
		}
		if tree != mergeGateTreeSHA(preview) {
			return errors.New("squash result differs from the merge preview")
		}
		before, err := runGit(ctx, m.Target, "rev-parse", "HEAD^{tree}")
		if err != nil {
			return err
		}
		if tree == before {
			return nil
		}
		_, err = runGit(ctx, m.Target, "commit", "-m", "Squash merge "+m.sourceRef)
		return err
	}
	_, err = runGit(ctx, m.Target, "merge-base", "--is-ancestor", source, m.branch)
	if err != nil {
		return fmt.Errorf("target branch does not contain the merged commit: %w", err)
	}
	return nil
}
