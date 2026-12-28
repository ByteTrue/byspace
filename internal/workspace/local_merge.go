package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
)

type LocalMerge struct {
	Target                  string
	repo, branch, sourceRef string
	sourceCheckout          string
}

// PlanLocalMerge resolves exact branch refs and the checkout Git assigned to the target.
func PlanLocalMerge(ctx context.Context, cwd, baseRef string, intoBase bool) (LocalMerge, error) {
	requestedBase := baseRef
	if requestedBase == "" {
		baseRef = ResolveDiffBaseRef(ctx, cwd)
	}
	if err := AssertSafeGitRef(baseRef, "base branch"); err != nil {
		return LocalMerge{}, err
	}
	head, err := runGit(ctx, cwd, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return LocalMerge{}, fmt.Errorf("local merge requires a checked-out branch: %w", err)
	}
	gitDir, repo, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return LocalMerge{}, err
	}
	meta, err := readWorktreeMetadata(filepath.Join(gitDir, "byspace", "worktree.json"))
	if err != nil {
		return LocalMerge{}, fmt.Errorf("read worktree base: %w", err)
	}
	var recorded string
	if meta != nil {
		recorded = recordedWorktreeBase(ctx, cwd, meta)
	}
	if recorded != "" {
		mismatch := requestedBase != "" && requestedBase != recorded
		if mismatch {
			return LocalMerge{}, fmt.Errorf("worktree base is %s; refresh the checkout before merging", recorded)
		}
		baseRef = recorded
	}
	base, err := resolveLocalMergeBase(ctx, cwd, baseRef)
	if err != nil {
		return LocalMerge{}, err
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
		local := "refs/heads/" + name
		upstream, err := runGit(ctx, cwd, "for-each-ref", "--format=%(upstream)", local)
		if err != nil {
			return LocalMerge{}, err
		}
		switch upstream {
		case base:
		case "":
			remoteSHA, err := mergeGateHeadSHA(ctx, cwd, base)
			if err != nil {
				return LocalMerge{}, err
			}
			localSHA, err := mergeGateHeadSHA(ctx, cwd, local)
			if err != nil {
				return LocalMerge{}, err
			}
			if localSHA != remoteSHA {
				return LocalMerge{}, errors.New("local base does not track the selected remote branch")
			}
		default:
			return LocalMerge{}, errors.New("local base tracks a different branch")
		}
		base = local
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
	var checkoutPath, targetPath string
	for field := range strings.SplitSeq(listing, "\x00") {
		if name, ok := strings.CutPrefix(field, "worktree "); ok {
			checkoutPath = name
		}
		if field == "branch "+base {
			if targetPath != "" {
				return LocalMerge{}, errors.New("base branch has multiple checkouts")
			}
			targetPath = checkoutPath
		}
	}
	if targetPath == "" {
		return LocalMerge{}, fmt.Errorf("check out %s in a worktree before merging", strings.TrimPrefix(base, "refs/heads/"))
	}
	return LocalMerge{Target: targetPath, repo: repo, branch: base, sourceRef: head, sourceCheckout: cwd}, nil
}

func resolveLocalMergeBase(ctx context.Context, cwd, ref string) (string, error) {
	if err := AssertSafeGitRef(ref, "base branch"); err != nil {
		return "", err
	}
	if strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/remotes/") {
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
		if candidate != local && candidate != remote {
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

func (m LocalMerge) verifySource(ctx context.Context, expected string) error {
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
	actual, err := mergeGateHeadSHA(ctx, m.Target, m.sourceRef)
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
func (m LocalMerge) checkIgnoredPaths(ctx context.Context, before, after string) error {
	changed, err := GitRawOutput(ctx, m.Target, "diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", before, after)
	if err != nil {
		return err
	}
	if changed == "" {
		return nil
	}
	ignored, err := GitRawOutput(ctx, m.Target, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	changedPaths := make(map[string]bool)
	for name := range strings.SplitSeq(changed, "\x00") {
		if name != "" {
			changedPaths[mergePathKey(name)] = true
		}
	}
	ignoredFiles := make(map[string]bool)
	for name := range strings.SplitSeq(ignored, "\x00") {
		if name == "" {
			continue
		}
		key := mergePathKey(name)
		ignoredFiles[key] = true
		if pathOrParentIn(key, changedPaths) {
			return fmt.Errorf("merge would overwrite ignored file %q", name)
		}
	}
	for name := range changedPaths {
		if pathOrParentIn(name, ignoredFiles) {
			return fmt.Errorf("merge would overwrite an ignored path at %q", name)
		}
	}
	return nil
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
		unsupported := errors.As(err, &exitErr) && exitErr.ExitCode() == 129
		if unsupported {
			return errors.New("local merge preview requires Git 2.38 or newer")
		}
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
	beforeTree, err := runGit(ctx, m.Target, "rev-parse", target+"^{tree}")
	if err != nil {
		return err
	}
	mergeTree := mergeGateTreeSHA(preview)
	if err := m.checkIgnoredPaths(ctx, beforeTree, mergeTree); err != nil {
		return err
	}
	mayBeNoOp := source == target || mergeTree == beforeTree
	if mayBeNoOp {
		_, ancestorErr := runGit(ctx, m.Target, "merge-base", "--is-ancestor", source, target)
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
	if _, err := runGit(ctx, m.Target, append(args, source)...); err != nil {
		return err
	}
	if strategy == "squash" {
		tree, err := runGit(ctx, m.Target, "write-tree")
		if err != nil {
			return err
		}
		if tree != mergeTree {
			return errors.New("squash result differs from the merge preview")
		}
		if _, err := runGit(ctx, m.Target, "commit", "-m", "Squash merge "+m.sourceRef); err != nil {
			return err
		}
		actualTree, err := runGit(ctx, m.Target, "rev-parse", "--verify", m.branch+"^{tree}")
		if err != nil {
			return err
		}
		if actualTree != mergeTree {
			return errors.New("the target branch tree differs from the squash preview")
		}
		return m.verifySource(ctx, source)
	}
	_, err = runGit(ctx, m.Target, "merge-base", "--is-ancestor", source, m.branch)
	if err != nil {
		return fmt.Errorf("target branch does not contain the merged commit: %w", err)
	}
	return m.verifySource(ctx, source)
}
