package skills

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
)

// Publish changes a skill file only if it still matches the installer's snapshot.
// A nil snapshot means create only; nil data removes an installed file on rollback.
func Publish(path string, data, previous []byte, mode os.FileMode) error {
	return Publisher{}.Publish(path, data, previous, mode)
}

// Publisher uses the host filesystem by default. Tests can interleave editor saves
// and filesystem failures at the two publication boundaries.
type Publisher struct {
	link        func(string, string) error
	removeSaved func(string) error
}

// Publish installs the snapshot or reports a conflict and its recovery path.
func (pub Publisher) Publish(path string, data, previous []byte, mode os.FileMode) error {
	if pub.link == nil {
		pub.link = os.Link
	}
	if pub.removeSaved == nil {
		pub.removeSaved = os.Remove
	}
	dir := filepath.Dir(path)
	if previous == nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	stage, err := os.MkdirTemp(dir, ".byspace-publish-")
	if err != nil {
		return err
	}
	defer os.Remove(stage) // Never remove a retained original.
	next := filepath.Join(stage, "next")
	if data != nil {
		defer os.Remove(next)
		if err := os.WriteFile(next, data, mode); err != nil {
			return err
		}
		if err := os.Chmod(next, mode); err != nil {
			return err
		}
	}
	if previous == nil {
		return os.Link(next, path)
	}
	if err := checkSnapshot(path, path, previous, mode); err != nil {
		return err
	}
	// A filesystem without hard links cannot safely restore the original.
	// Verify support before moving it, including on rollback-only removal.
	probe := filepath.Join(stage, "probe")
	if err := os.Link(path, probe); err != nil {
		return err
	}
	if err := os.Remove(probe); err != nil {
		return err
	}
	// Move the actual occupant aside before checking ownership. A check followed
	// by a replacing rename could destroy an intervening editor save.
	saved := filepath.Join(stage, "original")
	if err := os.Rename(path, saved); err != nil {
		return err
	}
	if err := pub.replaceSnapshot(path, saved, next, data, previous, mode); err != nil {
		if restore := os.Link(saved, path); restore != nil {
			return errors.Join(err, fmt.Errorf("original retained at %s: %w", saved, restore))
		}
		return errors.Join(err, os.Remove(saved))
	}
	// The change has committed. The caller must register its undo even if
	// cleanup leaves a recoverable backup.
	if err := pub.removeSaved(saved); err != nil {
		slog.Warn("skill published; original retained", "path", saved, "error", err)
	}
	return nil
}

func (pub Publisher) replaceSnapshot(path, saved, next string, data, previous []byte, mode os.FileMode) error {
	if err := checkSnapshot(path, saved, previous, mode); err != nil {
		return err
	}
	if data == nil {
		return nil
	}
	// Publish a complete file without ever replacing a newly created destination.
	return pub.link(next, path)
}

func checkSnapshot(path, saved string, previous []byte, mode os.FileMode) error {
	info, err := os.Lstat(saved)
	if err != nil {
		return err
	}
	// Windows exposes only the read-only attribute, not POSIX permission bits.
	mask := os.FileMode(0o777)
	if runtime.GOOS == "windows" {
		mask = 0o200
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&mask != mode.Perm()&mask {
		return fmt.Errorf("skill file changed at %s; retry the update", path)
	}
	current, err := os.ReadFile(saved)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, previous) {
		return fmt.Errorf("skill file changed at %s; retry the update", path)
	}
	return nil
}
