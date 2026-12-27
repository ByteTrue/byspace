package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/ByteTrue/byspace/internal/skills"
)

var bundledSkillsFS fs.FS = skills.BundledFS()

// defaultBundledSkills is the process-wide store New uses unless Options supplies one, so
// servers in one process share an extraction until the last server lease closes.
var defaultBundledSkills = newBundledSkillsStore(bundledSkillsFS, "")

// bundledSkillsStore owns the shared temporary extraction of the embedded skills bundle.
// Servers hold leases for their lifetime; the directory is created when first read and removed
// after the last lease closes.
type bundledSkillsStore struct {
	mu        sync.Mutex
	fsys      fs.FS
	tempRoot  string
	removeAll func(string) error
	dir       string
	refs      int
}

type bundledSkillsLease struct {
	store    *bundledSkillsStore
	closed   bool // guarded by store.mu, like the associated reference
	closeErr error
}

func newBundledSkillsStore(fsys fs.FS, tempRoot string) *bundledSkillsStore {
	return &bundledSkillsStore{
		fsys:      fsys,
		tempRoot:  tempRoot,
		removeAll: os.RemoveAll,
	}
}

func (s *bundledSkillsStore) acquire() *bundledSkillsLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs++
	return &bundledSkillsLease{store: s}
}

func (l *bundledSkillsLease) dir() (string, error) {
	s := l.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.closed {
		return "", errors.New("embedded skills lease is closed")
	}
	if s.dir != "" {
		return s.dir, nil
	}
	dir, err := os.MkdirTemp(s.tempRoot, "byspace-bundled-skills-*")
	if err != nil {
		return "", err
	}
	if err := extractBundledSkillsInto(s.fsys, dir); err != nil {
		if cleanupErr := s.removeAll(dir); cleanupErr != nil {
			return "", errors.Join(err, fmt.Errorf("remove partial embedded skills directory %s: %w", dir, cleanupErr))
		}
		return "", err
	}
	s.dir = dir
	return dir, nil
}

func (l *bundledSkillsLease) close() error {
	s := l.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.closed {
		return l.closeErr
	}
	l.closed = true
	s.refs--
	if s.refs > 0 || s.dir == "" {
		return nil
	}
	dir := s.dir
	s.dir = ""
	if err := s.removeAll(dir); err != nil {
		l.closeErr = fmt.Errorf("remove embedded skills directory %s: %w", dir, err)
	}
	return l.closeErr
}

func extractBundledSkillsInto(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(".", path)
		if relErr != nil || rel == "." {
			return relErr
		}
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			return readErr
		}
		if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
			return mkErr
		}
		return os.WriteFile(target, data, 0o644)
	})
}
