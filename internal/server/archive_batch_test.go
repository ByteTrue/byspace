package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestWorkspaceBatchFailureLeavesEverySessionRunning(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	ids := []string{"first", "second"}
	peers := make(map[string]*recordingNativeSession)
	for _, id := range ids {
		dir := t.TempDir()
		if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{WorkspaceID: id, Cwd: dir, Kind: "directory"}); err != nil {
			t.Fatal(err)
		}
		rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: id, WorkspaceID: id, Cwd: dir})
		peers[id] = newRecordingNativeSession()
		attachRecordingSession(t, srv, rec, peers[id])
	}
	last, err := srv.store.GetAgent("second")
	if err != nil || last == nil {
		t.Fatalf("read second agent: %v", err)
	}
	restore := relocateAgentRecordForFailedWrite(t, home, last.ID, last.Cwd)
	observer := attachRecordingSink(srv)
	const stamp = "2026-04-10T10:10:10Z"
	if _, err := srv.archiveWorkspaces(t.Context(), ids, stamp); err == nil {
		t.Fatal("late write failure reported success")
	}
	if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
		t.Errorf("failed batch published %d frames", len(frames))
	}
	for _, id := range ids {
		ws, ok := srv.workspaceRecord(id)
		rec, err := srv.store.GetAgent(id)
		if !ok || ws.ArchivedAt != nil || err != nil || rec == nil || rec.ArchivedAt != nil || peers[id].closes() != 0 {
			t.Errorf("failed batch changed %s: ws=%v agent=%+v closes=%d err=%v", id, ws.ArchivedAt, rec, peers[id].closes(), err)
		}
		nativeCalls(t, peers[id], []bool{true, false})
	}
	restore()
	if _, err := srv.archiveWorkspaces(t.Context(), ids, stamp); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		ws, ok := srv.workspaceRecord(id)
		rec, err := srv.store.GetAgent(id)
		if !ok || ws.ArchivedAt == nil || *ws.ArchivedAt != stamp || err != nil || rec == nil || rec.ArchivedAt == nil || *rec.ArchivedAt != stamp || peers[id].closes() != 1 {
			t.Errorf("retry did not commit %s with the common Undo stamp", id)
		}
		nativeCalls(t, peers[id], []bool{true, false, true})
	}
}

func TestWorkspaceArchiveOwnsOpenTabsAndParentCycles(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	dir := t.TempDir()
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{WorkspaceID: "ws", Cwd: dir, Kind: "directory"}); err != nil {
		t.Fatal(err)
	}
	peers := make(map[string]*recordingNativeSession)
	for id, labels := range map[string]map[string]string{
		"root": {},
		"open": {ParentAgentIDLabel: "root", OpenAgentTabLabelPrefix + "reader": "true"},
		"a":    {ParentAgentIDLabel: "b"},
		"b":    {ParentAgentIDLabel: "a"},
	} {
		rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: id, Cwd: dir, WorkspaceID: "ws", Labels: labels})
		peers[id] = newRecordingNativeSession()
		attachRecordingSession(t, srv, rec, peers[id])
	}
	if _, err := srv.archiveWorkspaces(t.Context(), []string{"ws"}, "2026-04-10T10:10:10Z"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"root", "open", "a", "b"} {
		t.Run(id, func(t *testing.T) {
			nativeCalls(t, peers[id], []bool{true})
			if peers[id].closes() != 1 {
				t.Fatalf("closed %d times", peers[id].closes())
			}
		})
	}
}

type retryArchiveCloseSession struct {
	*recordingNativeSession
	attempts int
}

func (s *retryArchiveCloseSession) Close() error {
	s.attempts++
	if s.attempts == 1 {
		return context.DeadlineExceeded
	}
	return s.recordingNativeSession.Close()
}

func TestArchiveRetryFinishesFailedCloseWithoutRepeatingNativeArchive(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "archive-close", Cwd: t.TempDir()})
	peer := &retryArchiveCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "archive"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close failure not reported: %v", err)
	}
	first, err := srv.store.GetAgent(rec.ID)
	if err != nil || first == nil || first.ArchivedAt == nil {
		t.Fatalf("missing durable archive before close: %+v %v", first, err)
	}
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "retry"); err != nil {
		t.Fatal(err)
	}
	nativeCalls(t, peer.recordingNativeSession, []bool{true})
	if peer.attempts != 2 || peer.closes() != 1 {
		t.Fatalf("lost cleanup owner after failed close: attempts=%d closes=%d", peer.attempts, peer.closes())
	}
	last, err := srv.store.GetAgent(rec.ID)
	if err != nil || last == nil || last.ArchivedAt == nil || *last.ArchivedAt != *first.ArchivedAt {
		t.Fatalf("retry changed committed archive stamp: %+v %v", last, err)
	}
}

func TestArchiveRefusesSupersededNativeOwnerBeforeCallingProvider(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "switched", Cwd: t.TempDir()})
	peer := newRecordingNativeSession()
	attachRecordingSession(t, srv, rec, peer)
	rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "replacement", NativeHandle: "replacement"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "archive"); err == nil {
		t.Fatal("archived a superseded runtime")
	}
	nativeCalls(t, peer, nil)
}

func TestArchiveConflictDoesNotReopenAConcurrentlyArchivedSession(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "concurrent", Cwd: t.TempDir()})
	peer := newRecordingNativeSession()
	attachRecordingSession(t, srv, rec, peer)
	const stamp = "2026-01-01T00:00:00Z"
	peer.onArchive(func(_ context.Context, archived bool) error {
		if !archived {
			return nil
		}
		_, _, err := srv.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
			*current = store.BuildArchivedAgentRecord(*current, stamp)
			return true
		})
		return err
	})
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "stale"); !errors.Is(err, store.ErrArchiveChanged) {
		t.Fatalf("expected a conflict, got %v", err)
	}
	nativeCalls(t, peer, []bool{true})
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != stamp {
		t.Fatalf("lost newer archive: %+v %v", saved, err)
	}
}

func TestArchiveRechecksChildVisibilityAfterNativePreparation(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	parent := seedArchiveAgent(t, srv, store.AgentRecord{ID: "parent", Cwd: t.TempDir()})
	child := seedArchiveAgent(t, srv, store.AgentRecord{ID: "child", Cwd: t.TempDir(), Labels: map[string]string{ParentAgentIDLabel: parent.ID}})
	peer := newRecordingNativeSession()
	attachRecordingSession(t, srv, child, peer)
	peer.onArchive(func(_ context.Context, archived bool) error {
		if !archived {
			return nil
		}
		_, _, err := srv.store.UpdateAgent(child.ID, func(rec *store.AgentRecord) bool {
			rec.Labels[OpenAgentTabLabelPrefix+"reader"] = "true"
			return true
		})
		return err
	})
	if err := srv.archiveAgentByID(t.Context(), parent.ID, "archive"); err == nil {
		t.Fatal("archive confirmed a different child set from the native operation")
	}
	nativeCalls(t, peer, []bool{true, false})
	saved, err := srv.store.GetAgent(child.ID)
	if err != nil || saved == nil || saved.ArchivedAt != nil || saved.Labels[OpenAgentTabLabelPrefix+"reader"] != "true" || saved.Labels[ParentAgentIDLabel] != parent.ID {
		t.Fatalf("changed child lost its tab or parent: %+v, %v", saved, err)
	}
}
