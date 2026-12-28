package server

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func worktreeLifecycleKey(path string) string {
	key := filepath.Clean(path)
	// Resolve the nearest existing ancestor, then reattach the missing suffix. Resolving only the
	// complete path gives a new worktree different keys before and after creation under a symlinked parent.
	current := key
	var missing []string
	for {
		if resolved, err := pathutil.CanonicalPath(current); err == nil {
			key = resolved
			for i := len(missing) - 1; i >= 0; i-- {
				key = filepath.Join(key, missing[i])
			}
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
	return filepath.Clean(key)
}

// withWorktreeLifecycle serializes activation and deletion of one checkout. Keep entries for the
// daemon lifetime: removing a mutex on unlock can split existing and new waiters across instances.
func (s *Server) withWorktreeLifecycle(path string, fn func() error) error {
	unlock := s.lockWorktreeLifecycle(path)
	defer unlock()
	return fn()
}

func (s *Server) lockWorktreeLifecycle(path string) func() {
	if ownership := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), path); ownership.Owned {
		path = ownership.Path
	}
	key := worktreeLifecycleKey(path)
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
