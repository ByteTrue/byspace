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
	"syscall"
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
		deleted := strings.Contains(entry.state, "D")
		// Unmerged entries report the index stages, hiding a replacement
		// directory or blocked parent in the working tree.
		unmerged := strings.Contains(entry.state, "U") || entry.state == "AA"
		if !deleted && !unmerged {
			continue
		}
		if err := checkDiscardRestore(root, entry.name, deleted); err != nil {
			return err
		}
	}

	// A path-limited reset uses the empty tree for an unborn HEAD.
	args := append([]string{"--literal-pathspecs", "reset", "-q", "HEAD", "--"}, paths...)
	if _, err := runGit(ctx, root, args...); err != nil {
		return err
	}
	// Restoring .gitignore can both hide selected files and expose private
	// ones. Clean only the individual files visible under the original rules
	// before restoring the ignore rules.
	after, err := discardStatus(ctx, root, paths, "all")
	if err != nil {
		return err
	}
	var tracked, untracked, ignoreFiles []string
	for _, entry := range after {
		switch {
		case entry.state == "??":
			untracked = append(untracked, entry.name)
		case path.Base(entry.name) == ".gitignore":
			ignoreFiles = append(ignoreFiles, entry.name)
		default:
			tracked = append(tracked, entry.name)
		}
	}
	if err := restoreDiscardFiles(ctx, root, tracked); err != nil {
		return err
	}
	if len(untracked) > 0 {
		args := append([]string{"--literal-pathspecs", "clean", "-f", "-q", "--"}, untracked...)
		if _, err := runGit(ctx, root, args...); err != nil {
			return err
		}
		if err := removeDiscardedFolders(root, paths, untracked); err != nil {
			return err
		}
	}
	return restoreDiscardFiles(ctx, root, ignoreFiles)
}

func restoreDiscardFiles(ctx context.Context, root string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	args := append([]string{"--literal-pathspecs", "checkout", "-q", "--"}, names...)
	_, err := runGit(ctx, root, args...)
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

type discardEntry struct{ state, name string }

// Keep both status columns and all filename whitespace. Disable rename
// detection so both sides of a staged move are checked independently.
func discardStatus(ctx context.Context, root string, paths []string, untracked string) ([]discardEntry, error) {
	args := append([]string{"--literal-pathspecs", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=" + untracked, "--"}, paths...)
	raw, err := GitRawOutput(ctx, root, args...)
	if err != nil || raw == "" {
		return nil, err
	}
	var entries []discardEntry
	for entry := range strings.SplitSeq(strings.TrimSuffix(raw, "\x00"), "\x00") {
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, errors.New("invalid git status for discard")
		}
		entries = append(entries, discardEntry{state: entry[:2], name: entry[3:]})
	}
	return entries, nil
}

func checkDiscardRestore(root, name string, deleted bool) error {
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
		last := i == len(parts)-1
		blockedParent := !last && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0)
		blockedLeaf := last && (deleted || info.IsDir() || info.Mode()&os.ModeSymlink != 0)
		if blockedParent || blockedLeaf {
			return fmt.Errorf("move %q before restoring %q", strings.Join(parts[:i+1], "/"), name)
		}
	}
	return nil
}

// Git leaves empty folders when given individual files. Only prune explicitly
// selected folders that contained discarded files. Rmdir cannot unlink a
// replacement file or delete ignored or newly arrived contents.
func removeDiscardedFolders(root string, paths, untracked []string) error {
	selected := make(map[string]bool, len(paths))
	for _, name := range paths {
		selected[name] = true
	}
	for _, name := range untracked {
		dir := path.Dir(name)
		if !selected[dir] {
			continue
		}
		delete(selected, dir)
		target := filepath.Join(root, filepath.FromSlash(dir))
		err := syscall.Rmdir(target)
		if err == nil || os.IsNotExist(err) {
			continue
		}
		if entries, readErr := os.ReadDir(target); readErr == nil && len(entries) > 0 {
			continue
		}
		return err
	}
	return nil
}
