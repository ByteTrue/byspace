package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
)

func worktreeLifecycleKey(path string) string {
	key, _ := resolveLifecyclePath(path)
	return key
}

// Only genuinely missing components can be reconstructed from an ancestor.
// Locks still need a stable fallback key, but cleanup must respect an unknown identity.
func resolveLifecyclePath(path string) (string, bool) {
	// Match the store's absolute cwd before taking the activation lock.
	key, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path), false
	}
	known := false
	// Resolve the nearest existing ancestor, then reattach the missing suffix. Resolving only the
	// complete path gives a new worktree different keys before and after creation under a symlinked parent.
	current := key
	var missing []string
	for {
		if resolved, err := pathutil.CanonicalPath(current); err == nil {
			known = true
			key = resolved
			for i := len(missing) - 1; i >= 0; i-- {
				key = filepath.Join(key, missing[i])
			}
			break
		}
		if _, err := os.Lstat(current); !os.IsNotExist(err) {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		key = strings.ToLower(key)
	}
	return filepath.Clean(key), known
}

// Checkout coordination includes aliases and paths awaiting creation.
// It grants no authority to delete the directory.
func (s *Server) checkoutLifecycleRoot(path string) (string, bool) {
	key := worktreeLifecycleKey(path)
	base := worktreeLifecycleKey(s.worktreesBaseDir())
	rel, err := filepath.Rel(base, key)
	if err != nil || !filepath.IsLocal(rel) {
		return key, false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		return key, false
	}
	return filepath.Join(base, parts[0], parts[1]), true
}

// withWorktreeLifecycle serializes activation and deletion of one checkout. Keep entries for the
// daemon lifetime: removing a mutex on unlock can split existing and new waiters across instances.
func (s *Server) withWorktreeLifecycle(path string, fn func() error) error {
	unlock := s.lockWorktreeLifecycle(path)
	defer unlock()
	return fn()
}

func (s *Server) lockWorktreeLifecycle(path string) func() {
	key, _ := s.checkoutLifecycleRoot(path)
	lock, _ := s.worktreeLifecycleLocks.LoadOrStore(key, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

func (s *Server) ensureWorkspaceForCwd(cwd string) (store.ProjectRecord, store.WorkspaceRecord, error) {
	var project store.ProjectRecord
	var workspace store.WorkspaceRecord
	err := s.withWorktreeLifecycle(cwd, func() error {
		if s.beforeWorktreeWorkspaceRegister != nil {
			s.beforeWorktreeWorkspaceRegister(cwd)
		}
		var err error
		project, workspace, err = s.store.EnsureWorkspaceForCwd(cwd)
		return err
	})
	return project, workspace, err
}

func (s *Server) createWorkspaceForDirectory(cwd, sourceProjectID string) (store.ProjectRecord, store.WorkspaceRecord, error) {
	var project store.ProjectRecord
	var workspace store.WorkspaceRecord
	err := s.withWorktreeLifecycle(cwd, func() error {
		var err error
		project, workspace, err = s.store.CreateWorkspaceForDirectory(cwd, sourceProjectID)
		return err
	})
	return project, workspace, err
}
