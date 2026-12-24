package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

// Register in socket arrival order, before launching the worker. Otherwise an
// immediate Undo can see an active workspace and return before archive starts.
// No lifecycle lock is held over project teardown: hooks can call the daemon.
type workspaceOperations struct {
	mu     sync.Mutex
	active []*workspaceOperation
}

type workspaceOperationKind string

var errStaleArchiveUndo = errors.New("this Undo does not match the current archive")
var errArchiveUndoRequested = errors.New("Undo requested for this archive")

type workspaceOperation struct {
	archiveID string
	ids       []string
	path      string
	kind      workspaceOperationKind
	force     bool
	// Only MCP archive requests deletion of an ordinary managed directory.
	directoryToRemove string
	// An ordinary restore waiting on an archive can still be promoted to Undo.
	pendingArchive *workspaceOperation
	cancel         context.CancelCauseFunc
	done           chan struct{}
	result         workspaceOperationResult
}

type workspaceOperationResult struct {
	archivedAt       *string
	archivedAgentIDs []string
	removedDirectory bool
	left             *directoryLeftBehind
	canceled         bool
	// Only err rejects the operation. shutdownErr prevents directory removal
	// after a successful commit and stays visible to local cleanup callers.
	shutdownErr error
	err         error
}

const (
	archiveOperation = "archive_workspace_request"
	undoOperation    = "workspace.archive.undo.request"
	restoreOperation = "workspace.recovery.restore.request"
)

func (op *workspaceOperation) wait() workspaceOperationResult {
	<-op.done
	return op.result
}

func (op *workspaceOperation) overlaps(other *workspaceOperation) bool {
	for _, id := range op.ids {
		if slices.Contains(other.ids, id) {
			return true
		}
	}
	if op.path == "" || other.path == "" {
		return false
	}
	sep := string(filepath.Separator)
	return op.path == other.path || strings.HasPrefix(op.path, other.path+sep) || strings.HasPrefix(other.path, op.path+sep)
}

func (s *Server) newWorkspaceOperation(kind workspaceOperationKind, ids []string, force bool) *workspaceOperation {
	op := &workspaceOperation{ids: ids, kind: kind, force: force, done: make(chan struct{})}
	if len(ids) > 0 {
		if rec, ok := s.workspaceRecord(ids[0]); ok && rec.Cwd != "" {
			path := rec.Cwd
			if owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), path); owned.Owned {
				path = owned.Path
			}
			op.path = worktreeLifecycleKey(path)
		}
	}
	return op
}

func (ops *workspaceOperations) finish(op *workspaceOperation) {
	ops.mu.Lock()
	defer ops.mu.Unlock()
	ops.active = slices.DeleteFunc(ops.active, func(p *workspaceOperation) bool { return p == op })
	close(op.done)
}

// A poll may skip this pass, but it must never queue a stale decision behind a user action.
func (s *Server) tryReserveMergeArchive(id string) (release func(), ok bool) {
	op := s.newWorkspaceOperation("merge", []string{id}, false)
	ops := &s.workspaceOperations
	ops.mu.Lock()
	defer ops.mu.Unlock()
	if slices.ContainsFunc(ops.active, op.overlaps) {
		return nil, false
	}
	ops.active = append(ops.active, op)
	return func() { ops.finish(op) }, true
}

// All ids in a worktree-scoped archive share a checkout. Each operation only
// waits on older overlapping operations, so the wait graph cannot cycle.
func (s *Server) reserveWorkspaceOperation(ctx context.Context, kind workspaceOperationKind, ids []string, force bool, stamp, archiveID string) func() workspaceOperationResult {
	op := s.newWorkspaceOperation(kind, ids, force)
	op.archiveID = archiveID
	return s.queueWorkspaceOperation(ctx, op, stamp)
}

func (s *Server) queueWorkspaceOperation(ctx context.Context, op *workspaceOperation, stamp string) func() workspaceOperationResult {
	kind, ids, archiveID := op.kind, op.ids, op.archiveID
	stale := func() workspaceOperationResult { return workspaceOperationResult{err: errStaleArchiveUndo} }
	if kind == undoOperation && archiveID == "" {
		return stale
	}
	ops := &s.workspaceOperations
	ops.mu.Lock()
	defer ops.mu.Unlock()
	var waiting []<-chan struct{}
	for i := len(ops.active) - 1; i >= 0; i-- {
		previous := ops.active[i]
		if !op.overlaps(previous) {
			continue
		}
		sameTarget := slices.Equal(previous.ids, ids)
		if len(waiting) == 0 && sameTarget && kind == undoOperation && previous.kind == restoreOperation {
			if previous.pendingArchive != nil {
				if previous.pendingArchive.archiveID != archiveID {
					return stale
				}
				previous.pendingArchive.cancel(errArchiveUndoRequested)
				previous.kind = undoOperation
				previous.archiveID = archiveID
			}
			return previous.wait
		}
		if len(waiting) == 0 && sameTarget && (previous.kind == kind || kind == restoreOperation && previous.kind == undoOperation) {
			if kind == undoOperation && previous.archiveID != archiveID {
				return stale
			}
			if previous.force != op.force || previous.directoryToRemove != op.directoryToRemove {
				return func() workspaceOperationResult {
					return workspaceOperationResult{err: errors.New("archive with different confirmation settings already in progress")}
				}
			}
			return previous.wait
		}
		if previous.kind == archiveOperation && sameTarget {
			if kind == undoOperation {
				if previous.archiveID != archiveID {
					return stale
				}
				previous.cancel(errArchiveUndoRequested)
			} else if kind == restoreOperation && op.pendingArchive == nil {
				op.pendingArchive = previous
			}
		}
		waiting = append(waiting, previous.done)
	}
	ctx, op.cancel = context.WithCancelCause(ctx)
	ops.active = append(ops.active, op)
	return func() workspaceOperationResult {
		defer ops.finish(op)
		defer op.cancel(nil)
		for _, done := range waiting {
			<-done
		}
		if kind == undoOperation || kind == restoreOperation {
			ops.mu.Lock()
			op.pendingArchive = nil
			undoID := ""
			if op.kind == undoOperation {
				undoID = op.archiveID
			}
			ops.mu.Unlock()
			op.result.err = s.recoverArchivedWorkspace(ctx, ids[0], undoID)
		} else {
			if stamp == "" {
				stamp = time.Now().UTC().Format(time.RFC3339Nano)
			}
			op.result = s.archiveWithConfirmation(ctx, op, stamp)
			if kind == archiveOperation && len(ids) == 1 {
				if op.result.archivedAt == nil && op.result.err == nil {
					op.result.err = errors.New("Workspace not found: " + ids[0])
				}
				// Only an explicit Undo restores the workspace after commit. A
				// disconnected caller can stop cleanup but cannot undo the stamp.
				undoRequested := errors.Is(context.Cause(ctx), errArchiveUndoRequested)
				if errors.Is(op.result.err, context.Canceled) || (undoRequested && op.result.err == nil) {
					op.result = workspaceOperationResult{canceled: true}
				}
			}
		}
		return op.result
	}
}
