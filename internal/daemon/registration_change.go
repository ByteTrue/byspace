package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/ByteTrue/byspace/internal/home"
)

// Change keeps registration and preference together across synchronous errors.
// A failed OS operation can itself be partial (Run written, approval reset
// refused), so compensate it just like a failed atomic config replacement.
func (r Registrar) Change(dir string, enabled bool, persist func() error) error {
	label := loginEntryName(dir)
	restore, err := r.Store.Snapshot(label)
	if err != nil {
		return err
	}
	restores := []func() error{restore}
	for _, legacy := range r.LegacyServices {
		for _, path := range []string{legacy.Definition, legacy.Enabled} {
			if path == "" {
				continue
			}
			undo, err := snapshotLoginFile(path, true)
			if err != nil {
				return err
			}
			restores = append(restores, undo)
		}
	}
	if enabled {
		err = r.Register(dir)
	} else {
		err = r.Unregister(dir)
	}
	if err == nil {
		err = persist()
	}
	if err == nil {
		return nil
	}
	var failed error
	for _, undo := range restores {
		failed = errors.Join(failed, undo())
	}
	if failed != nil {
		return fmt.Errorf("%w. BySpace failed to restore login registration %s (%w). Check startup settings and rerun install-service or uninstall-service with --home %q after resolving the error", err, label, failed, dir)
	}
	return err
}

func (inertLoginStore) Snapshot(string) (func() error, error) {
	return func() error { return nil }, nil
}

func (s fileLoginStore) Snapshot(label string) (func() error, error) {
	return snapshotLoginFile(s.path(label), false)
}

// Legacy cleanup only removes files. Keep symlink targets verbatim and
// never rewrite an existing sibling's definition during recovery.
func snapshotLoginFile(path string, legacy bool) (func() error, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return func() error {
			if legacy {
				return nil
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			return nil
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return nil, err
		}
		return func() error {
			if current, err := os.Readlink(path); err == nil && current == target {
				return nil
			}
			if !legacy {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return os.Symlink(target, path)
		}, nil
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid login entry %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return func() error {
		if current, err := os.Lstat(path); err == nil {
			if legacy {
				return nil
			}
			if current.Mode() == info.Mode() {
				if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, data) {
					return nil
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		return home.WriteAtomic(path, data, info.Mode().Perm())
	}, nil
}
