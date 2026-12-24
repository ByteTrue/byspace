package server

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

//go:embed all:skills/byspace*
var bundledSkillsFS embed.FS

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
	once     sync.Once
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
	if s != nil {
		s.mu.Lock()
		s.refs++
		s.mu.Unlock()
	}
	return &bundledSkillsLease{store: s}
}

func (l *bundledSkillsLease) dir() (string, error) {
	if l == nil || l.store == nil {
		return "", errors.New("embedded skills lease is not initialized")
	}
	return l.store.directory()
}

func (l *bundledSkillsLease) close() error {
	if l == nil {
		return nil
	}
	l.once.Do(func() {
		if l.store != nil {
			l.closeErr = l.store.release()
		}
	})
	return l.closeErr
}

func (s *bundledSkillsStore) directory() (string, error) {
	if s == nil {
		return "", errors.New("embedded skills store is not initialized")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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

func (s *bundledSkillsStore) release() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refs == 0 {
		return nil
	}
	s.refs--
	if s.refs > 0 || s.dir == "" {
		return nil
	}
	dir := s.dir
	s.dir = ""
	if err := s.removeAll(dir); err != nil {
		return fmt.Errorf("remove embedded skills directory %s: %w", dir, err)
	}
	return nil
}

func extractBundledSkillsInto(fsys fs.FS, dir string) error {
	return fs.WalkDir(fsys, "skills", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel("skills", path)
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
