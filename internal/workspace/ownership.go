package workspace

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
)

// WorktreeOwnership answers "is this directory a BySpace-managed worktree, and which one".
type WorktreeOwnership struct {
	Owned bool
	// Root is the per-repository directory BySpace keeps the worktrees of one repo under:
	// <worktrees-base>/<repo-hash>.
	Root string
	// Path is the worktree directory itself: <Root>/<slug>.
	Path string
}

// ResolveWorktreeOwnership recognizes the managed <repository>/<slug> layout,
// including stale directories whose Git registration has already been removed.
// An alias can identify a checkout without granting authority to dispose of it.
func ResolveWorktreeOwnership(worktreesBaseRoot, cwd string) WorktreeOwnership {
	if !filepath.IsAbs(worktreesBaseRoot) || !filepath.IsAbs(cwd) {
		return WorktreeOwnership{}
	}
	base, target := filepath.Clean(worktreesBaseRoot), filepath.Clean(cwd)
	rel, err := filepath.Rel(base, target)
	if err != nil || !filepath.IsLocal(rel) {
		return WorktreeOwnership{}
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return WorktreeOwnership{}
	}

	// Resolve from the home directory so redirects at the base, repository,
	// slug or a nested directory cannot authorize cleanup of another checkout.
	home, err := pathutil.CanonicalPath(filepath.Dir(base))
	if err != nil {
		return WorktreeOwnership{}
	}
	probe, expected := base, filepath.Join(home, filepath.Base(base))
	for i := 0; i <= len(parts); i++ {
		if i > 0 {
			probe = filepath.Join(probe, parts[i-1])
			expected = filepath.Join(expected, parts[i-1])
		}
		info, err := os.Lstat(probe)
		// Git rechecks the target after removal, before pruning. Only
		// accept absence below a verified repository directory. Lstat
		// distinguishes a dangling link from a genuinely missing entry.
		if i >= 2 && os.IsNotExist(err) {
			break
		}
		if err != nil || !info.IsDir() {
			return WorktreeOwnership{}
		}
		physical, err := pathutil.CanonicalPath(probe)
		if err != nil || physical != expected {
			return WorktreeOwnership{}
		}
	}
	root := filepath.Join(base, parts[0])
	return WorktreeOwnership{Owned: true, Root: root, Path: filepath.Join(root, parts[1])}
}

// IsWorktreeCheckoutPresent reports whether a worktree path still looks like its own checkout:
// the directory exists and contains a .git entry (a directory for a main checkout, a file for a
// linked worktree). A missing directory, an empty directory, or one whose .git link was removed
// must not fall through to an enclosing git repository.
func IsWorktreeCheckoutPresent(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	return HasWorktreeGitEntry(path)
}

// HasWorktreeGitEntry reports whether path directly contains a .git entry. It does not search
// parent directories, which is what separates a real checkout from an empty worktree directory
// nested inside another repository.
func HasWorktreeGitEntry(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(path, ".git"))
	return err == nil
}
