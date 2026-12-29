package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

// Register in socket arrival order, before launching the worker. Otherwise an
// immediate Undo can see an active workspace and return before archive starts.
// No lifecycle lock is held over project teardown: hooks can call the daemon.
type workspaceOperations struct {
	mu                 sync.Mutex
	active             []*workspaceOperation
	writerReservations []*writerReservation
}

type workspaceOperationKind string

var errStaleArchiveUndo = errors.New("this Undo does not match the current archive")

type workspaceOperation struct {
	interrupted    *schedule.InterruptedWorkspace
	expectedAction string
	archiveID      string
	review         string
	scope          *sessionAccessScope
	ids            []string
	path           string
	kind           workspaceOperationKind
	force          bool
	// Only MCP archive requests deletion of an ordinary managed directory.
	directoryToRemove string
	// An ordinary restore waiting on an archive can still be promoted to Undo.
	pendingArchive *workspaceOperation
	undo           *workspaceOperation // guarded by workspaceOperations.mu until done closes
	cancel         context.CancelFunc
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
	archiveOperation = "workspace.archive.request"
	undoOperation    = "workspace.archive.undo.request"
	restoreOperation = "workspace.recovery.restore.request"
)

func (op *workspaceOperation) wait() workspaceOperationResult {
	<-op.done
	// Release the archive reservation before waiting for recovery: Undo
	// itself needs that reservation. Its rejection leaves the commit intact.
	if op.result.archivedAt != nil && op.undo != nil {
		<-op.undo.done
		if op.undo.result.err == nil {
			return workspaceOperationResult{canceled: true}
		}
	}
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
			op.path, _ = s.checkoutLifecycleRoot(rec.Cwd)
		}
	}
	return op
}

// The caller may already have disconnected. A context only records its first
// cancellation, but a matching Undo still owns the archive's outcome.
func (op *workspaceOperation) requestUndoLocked(undo *workspaceOperation) {
	if op.cancel != nil {
		op.undo = undo
		op.cancel()
	}
}

func (ops *workspaceOperations) finish(op *workspaceOperation) {
	ops.mu.Lock()
	defer ops.mu.Unlock()
	// A queued Restore can still become Undo, but it cannot change an
	// archive reply once we have published it.
	op.cancel = nil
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
	var latestArchive *workspaceOperation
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
				previous.pendingArchive.requestUndoLocked(previous)
				previous.kind = undoOperation
				previous.archiveID = archiveID
			}
			return previous.wait
		}
		if len(waiting) == 0 && sameTarget && (previous.kind == kind || kind == restoreOperation && previous.kind == undoOperation) {
			if kind == undoOperation && previous.archiveID != archiveID {
				return stale
			}
			if previous.expectedAction != op.expectedAction {
				return func() workspaceOperationResult {
					return workspaceOperationResult{err: errors.New("a different recovery action is already in progress")}
				}
			}
			if previous.review != op.review || previous.force != op.force || previous.directoryToRemove != op.directoryToRemove {
				return func() workspaceOperationResult {
					return workspaceOperationResult{err: errors.New("archive with different confirmation settings already in progress")}
				}
			}
			return previous.wait
		}
		if previous.kind == archiveOperation && sameTarget && latestArchive == nil {
			latestArchive = previous
		}
		waiting = append(waiting, previous.done)
	}
	// Validate the newest action before canceling anything. An earlier
	// archive can still be queued on the other side of a Restore.
	if latestArchive != nil {
		switch kind {
		case undoOperation:
			if latestArchive.archiveID != archiveID {
				return stale
			}
			latestArchive.requestUndoLocked(op)
		case restoreOperation:
			op.pendingArchive = latestArchive
		}
	}
	ctx, op.cancel = context.WithCancel(ctx)
	ops.active = append(ops.active, op)
	run := func() {
		defer ops.finish(op)
		defer op.cancel()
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
			op.result.err = s.recoverArchivedWorkspace(ctx, ids[0], undoID, op.expectedAction)
		} else {
			if stamp == "" {
				stamp = time.Now().UTC().Format(time.RFC3339Nano)
			}
			op.result = s.archiveWithConfirmation(ctx, op, stamp)
			// Only a direct stop at a caller-context checkpoint is cancellation.
			// Native and rollback errors can also wrap context.Canceled.
			if kind == archiveOperation && len(ids) == 1 && op.result.err == context.Canceled && ctx.Err() == context.Canceled {
				op.result = workspaceOperationResult{canceled: true}
			}
		}
	}
	return func() workspaceOperationResult {
		run()
		return op.wait()
	}
}
