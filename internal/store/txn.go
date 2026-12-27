package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/home"
)

func (s *storeCore) writeAtomic(path string, data []byte, perm os.FileMode) error {
	if s.writeFile != nil {
		return s.writeFile(path, data, perm)
	}
	return home.WriteAtomic(path, data, perm)
}

func (s *storeCore) writeJSONValue(path string, value any, perm os.FileMode) error {
	data, err := home.EncodeJSON(value)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	return s.writeAtomic(path, data, perm)
}

type fileSnapshot struct {
	path    string
	data    []byte
	perm    os.FileMode
	existed bool
}

// fileTxn captures the previous bytes of each file it writes or removes so a synchronous
// failure across multiple files can restore the exact prior state. It is not a crash journal.
type fileTxn struct {
	core      *storeCore
	snapshots map[string]*fileSnapshot
	order     []string
	changed   map[string]bool
}

func newFileTxn(core *storeCore) *fileTxn {
	return &fileTxn{
		core:      core,
		snapshots: make(map[string]*fileSnapshot),
		changed:   make(map[string]bool),
	}
}

func (t *fileTxn) remember(path string) error {
	if _, ok := t.snapshots[path]; ok {
		return nil
	}
	snap := &fileSnapshot{path: path}
	info, err := os.Stat(path)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("path is a directory: %s", path)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		snap.data = data
		snap.perm = info.Mode().Perm()
		if snap.perm == 0 {
			snap.perm = 0o600
		}
		snap.existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	t.snapshots[path] = snap
	t.order = append(t.order, path)
	return nil
}

func (t *fileTxn) writeBytes(path string, data []byte, perm os.FileMode) error {
	if err := t.remember(path); err != nil {
		return err
	}
	if err := t.core.writeAtomic(path, data, perm); err != nil {
		return err
	}
	t.changed[path] = true
	return nil
}

func (t *fileTxn) writeJSON(path string, value any, perm os.FileMode) error {
	data, err := home.EncodeJSON(value)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	return t.writeBytes(path, data, perm)
}

func (t *fileTxn) writeJSONArray(path string, records any) error {
	return t.writeJSON(path, records, 0o600)
}

func (t *fileTxn) remove(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("refusing to remove directory: %s", path)
	}
	if err := t.remember(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	t.changed[path] = true
	return nil
}

func (t *fileTxn) removeTree(root string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return t.remove(root)
	}
	var files []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if err := t.remember(path); err != nil {
			return err
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return err
	}
	for _, path := range files {
		t.changed[path] = true
	}
	return os.RemoveAll(root)
}

func (t *fileTxn) rollback(cause error) error {
	if cause == nil {
		return nil
	}
	var errs []error
	for i := len(t.order) - 1; i >= 0; i-- {
		path := t.order[i]
		if !t.changed[path] {
			continue
		}
		snap := t.snapshots[path]
		var err error
		if snap.existed {
			err = t.core.writeAtomic(snap.path, snap.data, snap.perm)
		} else {
			err = os.Remove(snap.path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("rollback %s: %w", path, err))
		}
	}
	if len(errs) == 0 {
		return cause
	}
	return errors.Join(append([]error{cause}, errs...)...)
}
