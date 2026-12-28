package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DiscardPaths takes literal paths relative to the checkout root, even when
// the calling diff pane was opened in a subdirectory.
func DiscardPaths(ctx context.Context, cwd string, paths []string) error {
	return DiscardPathsInScope(ctx, cwd, paths, nil)
}

// DiscardPathsInScope checks the resolved selections under the caller's
// repository gate. Permission to use cwd alone need not cover the whole repo.
func DiscardPathsInScope(ctx context.Context, cwd string, paths []string, allows func(string) bool) error {
	missingSelection := len(paths) == 0 || strings.TrimSpace(cwd) == ""
	if missingSelection {
		return errors.New("discard requires a checkout and selected paths")
	}
	top, err := GitRawOutput(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	root := filepath.FromSlash(strings.TrimSuffix(top, "\n"))
	if !filepath.IsAbs(root) {
		return errors.New("discard requires a checkout root")
	}
	for _, name := range paths {
		local, err := discardLocalPath(name)
		if err != nil {
			return err
		}
		// A link may resolve into scope even though replacing its directory entry would escape it.
		target := filepath.Join(root, local)
		outside := allows != nil && (!allows(filepath.Dir(target)) || !allows(target))
		if outside {
			return fmt.Errorf("discard target %q is outside the session scope", name)
		}
	}
	// Checkout can remove a whole folder to restore one file, or a file
	// blocking a parent. Check the entire selection before unstaging any of it.
	before, err := discardStatus(ctx, root, paths, "no")
	if err != nil {
		return err
	}
	for _, entry := range before {
		if !strings.Contains(entry[:2], "D") {
			continue
		}
		if err := checkDiscardDeletion(root, entry[3:]); err != nil {
			return err
		}
	}

	// A path-limited reset uses the empty tree for an unborn HEAD.
	args := append([]string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}, paths...)
	if _, err := runGit(ctx, root, args...); err != nil {
		return err
	}
	after, err := discardStatus(ctx, root, paths, "normal")
	if err != nil {
		return err
	}
	var tracked, untracked []string
	for _, entry := range after {
		if entry[:2] == "??" {
			untracked = append(untracked, entry[3:])
		} else {
			tracked = append(tracked, entry[3:])
		}
	}
	if len(tracked) > 0 {
		args := append([]string{"--literal-pathspecs", "checkout", "-q", "--"}, tracked...)
		if _, err := runGit(ctx, root, args...); err != nil {
			return err
		}
	}
	if len(untracked) > 0 {
		args := append([]string{"--literal-pathspecs", "clean", "-fd", "-q", "--"}, untracked...)
		_, err = runGit(ctx, root, args...)
	}
	return err
}

func discardLocalPath(name string) (string, error) {
	local, err := filepath.Localize(name)
	invalid := err != nil || name == "." || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\\\x00")
	if invalid {
		return "", fmt.Errorf("invalid discard path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		winAlias := runtime.GOOS == "windows" && (strings.TrimRight(part, ". ") != part || strings.EqualFold(part, "git~1"))
		if strings.EqualFold(part, ".git") || winAlias {
			return "", fmt.Errorf("invalid discard path %q", name)
		}
	}
	return local, nil
}

// Keep both status columns and all filename whitespace. Disable rename
// detection so both sides of a staged move are checked independently.
func discardStatus(ctx context.Context, root string, paths []string, untracked string) ([]string, error) {
	args := append([]string{"--literal-pathspecs", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=" + untracked, "--"}, paths...)
	raw, err := GitRawOutput(ctx, root, args...)
	if err != nil || raw == "" {
		return nil, err
	}
	entries := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for _, entry := range entries {
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, errors.New("invalid git status for discard")
		}
	}
	return entries, nil
}

func checkDiscardDeletion(root, name string) error {
	path := root
	parts := strings.Split(name, "/")
	for i, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		blockedParent := !info.IsDir() || info.Mode()&os.ModeSymlink != 0
		if i == len(parts)-1 || blockedParent {
			return fmt.Errorf("move %q before restoring %q", strings.Join(parts[:i+1], "/"), name)
		}
	}
	return nil
}
