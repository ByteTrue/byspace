package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

type workspaceSource struct {
	Kind, Path, ProjectID, Cwd, Action, BranchName, WorktreeSlug, BaseBranch string
	RefName                                                                  *string
	CheckoutSource, GithubPrNumber                                           json.RawMessage
}

// These operations consume only local objects, including already fetched tracking refs.
func localGit(dir, input string, args ...string) (string, error) {
	return gitWithProtocol(dir, input, "", args...)
}
func gitWithProtocol(dir, input, protocol string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	options := []string{"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "credential.helper=", "-c", "safe.bareRepository=explicit", "-c", "submodule.recurse=false", "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "core.excludesFile=" + os.DevNull, "-c", "core.attributesFile=" + os.DevNull}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	configureGitProcess(cmd)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + protocol, "GIT_NO_LAZY_FETCH=1", "GIT_ATTR_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0"}
	cmd.Stdin = strings.NewReader(input)
	b, err := cmd.Output()
	return strings.TrimSuffix(string(b), "\n"), err
}

// Reject repository-defined external filters and config includes before checkout.
func repository(cwd string) (string, error) {
	root, err := localGit(cwd, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errors.New("not_git_repo: Git checkout required")
	}
	root = filepath.Clean(root)
	keys, err := localGit(cwd, "", "config", "--local", "--no-includes", "--list", "--name-only", "-z")
	if err != nil {
		return "", errors.New("invalid_config: Cannot validate repository settings")
	}
	if err := validateLocalConfig(keys); err != nil {
		return "", err
	}
	return root, nil
}

func validateLocalConfig(raw string) error {
	for entry := range strings.SplitSeq(raw, "\x00") {
		key, _, _ := strings.Cut(entry, "\n")
		k := strings.ToLower(key)
		if strings.HasPrefix(k, "filter.") || strings.HasPrefix(k, "include.") || strings.HasPrefix(k, "includeif.") || k == "extensions.worktreeconfig" || k == "core.worktree" {
			return errors.New("invalid_config: Unsupported repository settings")
		}
	}
	return nil
}

func treeDirectory(home, root, slug string) (string, error) {
	doc, err := config.Read(home)
	if err != nil {
		return "", err
	}
	base := filepath.Join(home, "worktrees")
	if v, ok := doc.Get("worktrees.root"); ok {
		if dir, _ := v.(string); dir != "" {
			base = expand(dir)
		}
	}
	if !filepath.IsLocal(slug) || slug == "." || strings.ContainsAny(slug, "/\\:") || strings.TrimSpace(slug) != slug {
		return "", errors.New("invalid_slug: Invalid worktree slug")
	}
	hash := sha256.Sum256([]byte(root))
	parent := filepath.Join(base, fmt.Sprintf("%x", hash[:8]))
	if err = safeTreeParent(parent, true); err != nil {
		return "", err
	}
	return filepath.Join(parent, slug), nil
}

func safeTreeParent(path string, create bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("worktree_path: Invalid root")
	}
	for dir := path; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) && create {
			continue
		}
		if err != nil || !st.IsDir() {
			return errors.New("worktree_path: Unsafe worktree root")
		}
	}
	if create {
		return os.MkdirAll(path, 0700)
	}
	return nil
}

func (d *directoryTx) newWorktree(s workspaceSource, w result) (string, error) {
	cwd := expand(s.Cwd)
	if s.ProjectID != "" {
		var projectRoot string
		if err := d.QueryRow("SELECT root FROM projects WHERE id=?", s.ProjectID).Scan(&projectRoot); err != nil {
			return "", errors.New("project_not_found: Project not found")
		}
		if cwd != "" && cwd != projectRoot {
			return "", errors.New("project_mismatch: Project root mismatch")
		}
		cwd = projectRoot
	}
	if cwd == "" {
		return "", errors.New("source_required: cwd or projectId is required")
	}
	root, err := repository(cwd)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil || !filepath.IsLocal(relative) {
		return "", errors.New("invalid_path: Invalid project subdirectory")
	}
	slug := s.WorktreeSlug
	if slug == "" {
		slug = opaque("worktree")
	}
	path, err := treeDirectory(d.a.home, root, slug)
	if err != nil {
		return "", err
	}
	plan, err := resolveTree(root, s, slug)
	if err != nil {
		return "", err
	}
	base := path
	for n := 1; ; n++ {
		var reserved bool
		if err = d.QueryRow("SELECT EXISTS(SELECT 1 FROM managed_trees WHERE path=?)", path).Scan(&reserved); err != nil {
			return "", err
		}
		err = os.ErrExist
		if !reserved {
			err = os.Mkdir(path, 0700)
		}
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) || n > 1000 {
			return "", errors.New("worktree_path: Cannot reserve worktree directory")
		}
		path = fmt.Sprintf("%s-%d", base, n)
	}
	if err = d.addTree(root, path, plan); err != nil {
		return "", err
	}
	if d.copyAllowed {
		if err = copyIncluded(d.a.home, root, path); err != nil {
			return "", errors.New("worktree_copy_failed: Cannot copy authorized files into new worktree")
		}
	}
	if err = d.recordTree(root, path, plan); err != nil {
		return "", err
	}
	branch, ref := plan.branch, plan.ref
	dir := filepath.Join(path, relative)
	if safeTreeParent(dir, false) != nil {
		return "", errors.New("directory_not_found: Project subdirectory not found")
	}
	p, err := d.project(cwd)
	if err != nil {
		return "", err
	}
	for _, k := range []string{"projectId", "projectKind", "projectRootPath", "projectDisplayName", "projectCustomName"} {
		w[k] = p[k]
	}
	w["workspaceKind"], w["branch"], w["baseBranch"] = "worktree", branch, ref
	w["gitRuntime"] = result{"currentBranch": branch, "isPaseoOwnedWorktree": true}
	return dir, nil
}

type treePlan struct {
	branch, ref, commit string
	existing            bool
}

func resolveTree(root string, s workspaceSource, slug string) (treePlan, error) {
	var p treePlan
	if len(s.CheckoutSource) > 0 || len(s.GithubPrNumber) > 0 {
		return p, errors.New("not_allowed: A verified change request source is required")
	}
	if s.Action != "" && s.Action != "branch-off" && s.Action != "checkout" {
		return p, errors.New("invalid_action: Unknown worktree action")
	}
	checkout := s.Action == "checkout"
	ref := s.BaseBranch
	if s.RefName != nil {
		ref = strings.TrimSpace(*s.RefName)
	}
	if ref == "" {
		if checkout {
			return p, errors.New("missing_checkout_target: A checkout branch is required")
		}
		if s.RefName != nil {
			return p, errors.New("invalid_ref: Empty base ref")
		}
		ref, _ = localGit(root, "", "symbolic-ref", "-q", "refs/remotes/origin/HEAD")
		if ref == "" {
			ref = "HEAD"
		}
	}
	refs, err := localGit(root, "", "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return p, errors.New("invalid_ref: Cannot list branches")
	}
	available := map[string]bool{}
	remote := ""
	for k := range strings.SplitSeq(refs, "\n") {
		available[k] = true
		if r, ok := strings.CutPrefix(k, "refs/remotes/"); ok {
			name, key, _ := strings.Cut(r, "/")
			if key == ref && (remote == "" || name == "origin") {
				remote = k
			}
		}
	}
	if !strings.HasPrefix(ref, "refs/") && ref != "HEAD" {
		switch {
		case checkout && available["refs/heads/"+ref]:
			ref = "refs/heads/" + ref
		case available["refs/remotes/"+ref]:
			ref = "refs/remotes/" + ref
		case remote != "":
			ref = remote
		case available["refs/heads/"+ref]:
			ref = "refs/heads/" + ref
		case available["refs/tags/"+ref]:
			ref = "refs/tags/" + ref
		}
	}
	p.ref = ref
	p.commit, err = localGit(root, "", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return p, errors.New("invalid_ref: Cannot resolve base")
	}
	p.branch = s.BranchName
	if p.branch == "" {
		p.branch = slug
	}
	if checkout {
		switch {
		case strings.HasPrefix(ref, "refs/heads/"):
			p.branch = strings.TrimPrefix(ref, "refs/heads/")
			trees, e := localGit(root, "", "worktree", "list", "--porcelain", "-z")
			if e != nil {
				return p, e
			}
			p.existing = !strings.Contains(trees, "\x00branch "+ref+"\x00")
		case strings.HasPrefix(ref, "refs/remotes/"):
			_, p.branch, _ = strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/")
		default:
			return p, errors.New("invalid_ref: Checkout requires a branch")
		}
	}
	valid, err := localGit(root, "", "check-ref-format", "--branch", p.branch)
	if err != nil || valid != p.branch || p.branch == "HEAD" {
		return p, errors.New("invalid_branch: Invalid branch name")
	}
	if !p.existing {
		orig := p.branch
		for n := 1; available["refs/heads/"+p.branch]; n++ {
			p.branch = fmt.Sprintf("%s-%d", orig, n)
		}
	}
	return p, nil
}

// The caller exclusively reserved an empty destination before invoking Git.
func (d *directoryTx) addTree(root, path string, p treePlan) error {
	args := []string{"worktree", "add", "--", path, p.branch}
	if p.branch == "" {
		args = []string{"worktree", "add", "--detach", "--", path, p.commit}
	} else if !p.existing {
		args = []string{"worktree", "add", "--no-track", "-b", p.branch, "--", path, p.commit}
	}
	if _, err := localGit(root, "", args...); err != nil {
		os.Remove(path)
		return errors.New("worktree_failed: Git worktree creation failed")
	}
	d.abortTree = func() {
		if _, e := localGit(root, "", "worktree", "remove", "--force", "--", path); e == nil && !p.existing && p.branch != "" {
			localGit(root, "", "update-ref", "-d", "refs/heads/"+p.branch, p.commit)
		}
	}
	return nil
}
