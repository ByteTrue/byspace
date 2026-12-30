package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
)

type LocalMergeOptions struct {
	Cwd, BaseRef, Strategy string
	IntoBase               bool
}

type localMerge struct {
	target                  string
	repo, branch, sourceRef string
	sourceCheckout          string
}

// MergeLocal selects both branches under the same repository gate as checkout
// writers. The caller must authorize and protect the resolved target before
// invoking apply. No part of a squash may run outside either guard.
func MergeLocal(ctx context.Context, opts LocalMergeOptions, withTarget func(string, func() error) error) error {
	gitDir, repo, err := ResolveGitDirs(ctx, opts.Cwd)
	if err != nil {
		return err
	}
	return withRepositoryMutation(ctx, repo, func() error {
		merge, err := planLocalMerge(ctx, opts, gitDir, repo)
		if err != nil {
			return err
		}
		return withTarget(merge.target, func() error { return merge.apply(ctx, opts.Strategy) })
	})
}

func planLocalMerge(ctx context.Context, opts LocalMergeOptions, gitDir, repo string) (localMerge, error) {
	cwd, baseRef := opts.Cwd, opts.BaseRef
	head, err := runGit(ctx, cwd, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return localMerge{}, fmt.Errorf("local merge requires a checked-out branch: %w", err)
	}
	meta, err := readWorktreeMetadata(gitDir)
	if err != nil {
		return localMerge{}, fmt.Errorf("read worktree base: %w", err)
	}
	var recorded string
	if meta != nil {
		recorded = recordedWorktreeBase(ctx, cwd, meta)
	}
	if recorded != "" {
		matches := baseRef == recorded || baseRef == BranchNameFromRef(recorded)
		mismatch := baseRef != "" && !matches
		if mismatch {
			return localMerge{}, fmt.Errorf("worktree base is %s; refresh the checkout before merging", recorded)
		}
		baseRef = recorded
	} else if baseRef == "" {
		baseRef = resolveRepositoryBaseRef(ctx, cwd)
	}
	base, err := resolveLocalMergeBase(ctx, cwd, baseRef)
	if err != nil {
		return localMerge{}, err
	}
	if !opts.IntoBase {
		root, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
		if err != nil {
			return localMerge{}, err
		}
		if head == base {
			return localMerge{}, errors.New("cannot merge a branch into itself")
		}
		return localMerge{target: root, repo: repo, branch: head, sourceRef: base}, nil
	}
	if name, ok := strings.CutPrefix(base, "refs/remotes/origin/"); ok {
		local := "refs/heads/" + name
		upstream, err := runGit(ctx, cwd, "for-each-ref", "--format=%(upstream)", local)
		if err != nil {
			return localMerge{}, err
		}
		switch upstream {
		case base:
		case "":
			remoteSHA, err := mergeGateHeadSHA(ctx, cwd, base)
			if err != nil {
				return localMerge{}, err
			}
			localSHA, err := mergeGateHeadSHA(ctx, cwd, local)
			if err != nil {
				return localMerge{}, err
			}
			if localSHA != remoteSHA {
				return localMerge{}, errors.New("local base does not track the selected remote branch")
			}
		default:
			return localMerge{}, errors.New("local base tracks a different branch")
		}
		base = local
	}
	if !strings.HasPrefix(base, "refs/heads/") {
		return localMerge{}, errors.New("select a local base branch for merge")
	}
	if head == base {
		return localMerge{}, errors.New("cannot merge a branch into itself")
	}
	listing, err := runGit(ctx, cwd, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return localMerge{}, err
	}
	var checkoutPath, targetPath string
	for field := range strings.SplitSeq(listing, "\x00") {
		if name, ok := strings.CutPrefix(field, "worktree "); ok {
			checkoutPath = name
		}
		if field == "branch "+base {
			if targetPath != "" {
				return localMerge{}, errors.New("base branch has multiple checkouts")
			}
			targetPath = checkoutPath
		}
	}
	if targetPath == "" {
		return localMerge{}, fmt.Errorf("check out %s in a worktree before merging", strings.TrimPrefix(base, "refs/heads/"))
	}
	return localMerge{target: targetPath, repo: repo, branch: base, sourceRef: head, sourceCheckout: cwd}, nil
}

func resolveLocalMergeBase(ctx context.Context, cwd, ref string) (string, error) {
	if err := AssertSafeGitRef(ref, "base branch"); err != nil {
		return "", err
	}
	qualified := strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/remotes/")
	if qualified {
		if _, err := runGit(ctx, cwd, "show-ref", "--verify", "--quiet", ref); err != nil {
			return "", fmt.Errorf("cannot resolve base branch %s: %w", ref, err)
		}
		return ref, nil
	}
	if strings.HasPrefix(ref, "refs/") {
		return "", errors.New("local merge requires a branch ref")
	}
	local, remote := "refs/heads/"+ref, "refs/remotes/"+ref
	output, err := runGit(ctx, cwd, "for-each-ref", "--format=%(refname)", local, remote)
	if err != nil {
		return "", err
	}
	var resolved string
	for candidate := range strings.SplitSeq(output, "\n") {
		matches := candidate == local || candidate == remote
		if !matches {
			continue
		}
		if resolved != "" {
			return "", errors.New("base branch is ambiguous; use a full branch ref")
		}
		resolved = candidate
	}
	if resolved == "" {
		return "", fmt.Errorf("base branch %s does not exist", ref)
	}
	return resolved, nil
}

func (m localMerge) validateTarget(ctx context.Context, expected string) error {
	gitDir, repo, err := ResolveGitDirs(ctx, m.target)
	if err != nil {
		return err
	}
	if !pathutil.AreEquivalent(repo, m.repo) {
		return errors.New("target checkout belongs to a different repository")
	}
	root, err := runGit(ctx, m.target, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if !pathutil.AreEquivalent(root, m.target) {
		return errors.New("target checkout has moved")
	}
	head, err := runGit(ctx, m.target, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return err
	}
	if head != m.branch {
		return errors.New("target branch changed before merge")
	}
	if err := checkCheckoutIdle(gitDir); err != nil {
		return err
	}
	if expected == "" {
		return nil
	}
	current, err := mergeGateHeadSHA(ctx, m.target, "HEAD")
	if err != nil {
		return err
	}
	if current != expected {
		return errors.New("target advanced during merge; inspect both checkouts")
	}
	return nil
}

func (m localMerge) requireCleanTarget(ctx context.Context, expected string) error {
	if err := m.validateTarget(ctx, expected); err != nil {
		return err
	}
	status, err := runGit(ctx, m.target, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("target has uncommitted changes")
	}
	return nil
}

func (m localMerge) verifySource(ctx context.Context, expected string) error {
	if m.sourceCheckout != "" {
		_, repo, err := ResolveGitDirs(ctx, m.sourceCheckout)
		if err != nil {
			return err
		}
		if !pathutil.AreEquivalent(repo, m.repo) {
			return errors.New("working checkout changed repositories during merge")
		}
		head, err := runGit(ctx, m.sourceCheckout, "symbolic-ref", "--quiet", "HEAD")
		if err != nil {
			return err
		}
		if head != m.sourceRef {
			return errors.New("working branch changed during merge; inspect both checkouts")
		}
	}
	actual, err := mergeGateHeadSHA(ctx, m.target, m.sourceRef)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("source branch advanced during merge; inspect both checkouts")
	}
	return nil
}

// Git's non-fast-forward backend can replace ignored paths despite
// --no-overwrite-ignore. Compare the paths the preview would write with the
// ignored files on disk, including file-to-directory changes.
func (m localMerge) checkIgnoredPaths(ctx context.Context, before, after string) error {
	changed, err := GitRawOutput(ctx, m.target, "diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", before, after)
	if err != nil {
		return err
	}
	if changed == "" {
		return nil
	}
	// No exclude rules: include ignored data, but collapse entirely untracked
	// directories (such as node_modules) instead of enumerating their contents.
	others, err := GitRawOutput(ctx, m.target, "ls-files", "--others", "--directory", "-z")
	if err != nil {
		return err
	}
	changedPaths := make(map[string]bool)
	for name := range strings.SplitSeq(changed, "\x00") {
		if name != "" {
			changedPaths[mergePathKey(name)] = true
		}
	}
	untracked := make(map[string]bool)
	for name := range strings.SplitSeq(others, "\x00") {
		if name == "" {
			continue
		}
		key := mergePathKey(strings.TrimSuffix(name, "/"))
		if pathOrParentIn(key, changedPaths) {
			return fmt.Errorf("merge would overwrite untracked path %q", name)
		}
		untracked[key] = true
	}
	for name := range strings.SplitSeq(changed, "\x00") {
		if name == "" {
			continue
		}
		if !pathOrParentIn(mergePathKey(name), untracked) {
			continue
		}
		if err := checkUntrackedMergePath(m.target, name); err != nil {
			return err
		}
	}
	return nil
}

// Inspect just the incoming path inside a collapsed directory. A sibling
// cache is harmless, but a file or symlink in the way must not be replaced.
func checkUntrackedMergePath(root, name string) error {
	current := root
	for part := range strings.SplitSeq(name, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			break
		}
	}
	return fmt.Errorf("merge would overwrite an untracked path at %q", name)
}

func pathOrParentIn(name string, files map[string]bool) bool {
	for name != "." {
		if files[name] {
			return true
		}
		name = path.Dir(name)
	}
	return false
}

func mergePathKey(name string) string {
	if runtime.GOOS == "linux" {
		return name
	}
	return strings.ToLower(name)
}

// apply preflights the commit graph before touching the checkout. Git owns the actual
// worktree and ref update. If a concurrent external writer causes Git to stop mid-merge,
// report the failure and leave Git's recovery state available.
func (m localMerge) apply(ctx context.Context, strategy string) error {
	if err := m.requireCleanTarget(ctx, ""); err != nil {
		return err
	}
	source, err := mergeGateHeadSHA(ctx, m.target, m.sourceRef)
	if err != nil {
		return fmt.Errorf("resolve merge source: %w", err)
	}
	target, err := mergeGateHeadSHA(ctx, m.target, m.branch)
	if err != nil {
		return err
	}
	preview, err := previewMerge(ctx, m.target, MergeDryRunResult{TargetSha: target, SourceSha: source})
	if err != nil {
		return fmt.Errorf("cannot merge cleanly into %s: %w", strings.TrimPrefix(m.branch, "refs/heads/"), err)
	}
	if !preview.Clean {
		return fmt.Errorf("merge conflict in %s", strings.TrimPrefix(m.branch, "refs/heads/"))
	}
	beforeTree, err := runGit(ctx, m.target, "rev-parse", target+"^{tree}")
	if err != nil {
		return err
	}
	mergeTree := preview.MergeTreeSha
	if err := m.checkIgnoredPaths(ctx, beforeTree, mergeTree); err != nil {
		return err
	}
	mayBeNoOp := source == target || mergeTree == beforeTree
	if mayBeNoOp {
		_, ancestorErr := runGit(ctx, m.target, "merge-base", "--is-ancestor", source, target)
		nothingToMerge := ancestorErr == nil || strategy == "squash"
		if nothingToMerge {
			return errors.New("base and working branch have nothing to merge in this direction")
		}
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
	if err := m.verifySource(ctx, source); err != nil {
		return err
	}
	if err := m.requireCleanTarget(ctx, target); err != nil {
		return err
	}
	if _, err := runGit(ctx, m.target, append(args, source)...); err != nil {
		return err
	}
	if strategy == "squash" {
		if err := m.commitSquash(ctx, preview); err != nil {
			return fmt.Errorf("squash stopped; inspect the index in %s: %w", m.target, err)
		}
	}
	return m.verifyResult(ctx, preview, strategy)
}

func (m localMerge) commitSquash(ctx context.Context, preview MergeDryRunResult) error {
	// A post-merge hook or an external Git process can change HEAD or the
	// index despite the daemon's gate. Never commit a known mismatch.
	if err := m.verifySource(ctx, preview.SourceSha); err != nil {
		return err
	}
	if err := m.validateTarget(ctx, preview.TargetSha); err != nil {
		return err
	}
	tree, err := runGit(ctx, m.target, "write-tree")
	if err != nil {
		return err
	}
	if tree != preview.MergeTreeSha {
		return errors.New("squash index differs from the merge preview")
	}
	_, err = runGit(ctx, m.target, "commit", "-m", "Squash merge "+m.sourceRef)
	return err
}

func (m localMerge) verifyResult(ctx context.Context, preview MergeDryRunResult, strategy string) error {
	if err := m.validateTarget(ctx, ""); err != nil {
		return err
	}
	result, err := runGit(ctx, m.target, "log", "-1", "--no-show-signature", "--format=%H %T %P", m.branch, "--")
	if err != nil {
		return err
	}
	commit, rest, _ := strings.Cut(result, " ")
	tree, parents, _ := strings.Cut(rest, " ")
	if tree != preview.MergeTreeSha {
		return errors.New("target tree differs from the merge preview; inspect both checkouts")
	}
	fastForward := commit == preview.SourceSha && commit != preview.TargetSha
	mergeCommit := parents == preview.TargetSha+" "+preview.SourceSha
	valid := fastForward || mergeCommit
	if strategy == "squash" {
		valid = parents == preview.TargetSha
	}
	if !valid {
		return errors.New("unexpected merge history on the target branch; inspect both checkouts")
	}
	return m.verifySource(ctx, preview.SourceSha)
}

func checkCheckoutIdle(gitDir string) error {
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
	return nil
}
