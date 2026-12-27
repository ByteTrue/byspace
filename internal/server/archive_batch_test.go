package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func openArchiveServiceTunnel(t *testing.T, srv *Server, workspaceID string, handle *scriptedCloseTunnelHandle) {
	t.Helper()
	provider := &orderedTestProvider{id: "archive-test", open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
		events.OnEvent("ready", "https://archive.example.test", "ephemeral", "", "")
		return handle, nil
	}}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	openTestTunnelExposure(t, srv.tunnelManager, provider.ID(), scriptTunnelExposureID(workspaceID, "web"))
}

func TestWorkspaceArchiveRetainsCheckoutIfServiceTunnelFailsToClose(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: errors.New("tunnel still running")}
	openArchiveServiceTunnel(t, srv, ws.WorkspaceID, handle)
	result := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	left, _ := result["directoryLeftBehind"].(map[string]any)
	if result["error"] != nil || result["archivedAt"] == nil || left["path"] != dir || !isDirectory(dir) {
		t.Fatalf("failed tunnel cleanup should retain the checkout after commit: %+v, exists=%v", result, isDirectory(dir))
	}
	if calls, closed := handle.snapshot(); calls != 1 || closed || srv.scriptTunnelSnapshot(ws.WorkspaceID, "web")["state"] != "error" {
		t.Fatalf("lost tunnel cleanup owner: calls=%d closed=%v", calls, closed)
	}
	srv.closeWorkspaceScriptTunnel(ws.WorkspaceID, "web")
	if calls, closed := handle.snapshot(); calls != 2 || !closed {
		t.Fatalf("cleanup retry: calls=%d closed=%v", calls, closed)
	}
}

func TestWorkspaceArchiveReportsNativeCancellationToConnectedCaller(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "interrupted-native", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := newRecordingNativeSession()
	peer.failArchive(func(bool) error { return context.Canceled })
	attachRecordingSession(t, srv, rec, peer)
	ack := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	nativeCalls(t, peer, []bool{true})
	if ack["error"] == nil || ack["canceled"] != false || ack["archivedAt"] != nil {
		t.Errorf("provider cancellation was treated as caller cancellation: %+v", ack)
	}
	if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt != nil || peer.closes() != 0 {
		t.Errorf("native failure retired the workspace: %+v closes=%d", current, peer.closes())
	}
}

func TestWorkspaceArchiveDisconnectDuringNativeKeepsCommitAndReportsRetainedCheckout(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "during-native", WorkspaceID: ws.WorkspaceID, Cwd: dir})
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	peer := newRecordingNativeSession()
	peer.onArchive(func(nativeCtx context.Context, _ bool) error {
		disconnect()
		return nativeCtx.Err()
	})
	attachRecordingSession(t, srv, rec, peer)
	run := srv.reserveWorkspaceOperation(ctx, archiveOperation, []string{ws.WorkspaceID}, false, "", "first")
	second := sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)
	result := run()
	ack := archiveResponse(t, second)
	nativeCalls(t, peer, []bool{true})
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || ack["archivedAt"] != *saved.ArchivedAt || peer.closes() != 1 {
		t.Fatalf("disconnect interrupted native commit: %+v err=%v closes=%d", ack, err, peer.closes())
	}
	left, _ := ack["directoryLeftBehind"].(map[string]any)
	if ack["canceled"] != false || ack["error"] != nil || left["path"] != dir || !isDirectory(dir) {
		t.Fatalf("checkout not retained after disconnect: %+v", ack)
	}
	if left["reason"] != "Workspace cleanup did not complete" || result.shutdownErr != nil {
		t.Fatalf("ordinary disconnect was reported as a shutdown failure: %+v err=%v", left, result.shutdownErr)
	}
}

func TestWorkspaceArchiveRetiresServiceTunnelOnlyAfterCommit(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "service-owner", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := newRecordingNativeSession()
	peer.failArchive(func(bool) error { return errors.New("native refused") })
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	handle := &scriptedCloseTunnelHandle{}
	openArchiveServiceTunnel(t, srv, ws.WorkspaceID, handle)
	if rejected := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); rejected["error"] == nil || rejected["archivedAt"] != nil {
		t.Fatalf("expected archive rejection: %+v", rejected)
	}
	if calls, closed := handle.snapshot(); calls != 0 || closed || srv.scriptTunnelSnapshot(ws.WorkspaceID, "web")["state"] != "ready" {
		t.Fatalf("failed archive stopped a live service tunnel: calls=%d closed=%v", calls, closed)
	}
	peer.failArchive(nil)
	if accepted := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); accepted["error"] != nil || accepted["archivedAt"] == nil {
		t.Fatalf("expected archive retry to commit: %+v", accepted)
	}
	if calls, closed := handle.snapshot(); calls != 1 || !closed || srv.scriptTunnelSnapshot(ws.WorkspaceID, "web") != nil {
		t.Fatalf("committed archive failed to retire the tunnel once: calls=%d closed=%v", calls, closed)
	}
}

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

func TestArchiveRPCDoesNotRejectCommittedAgentOnFailedClose(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "rpc-close", Cwd: t.TempDir()})
	peer := &retryArchiveCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	srv.handleArchiveAgent(t.Context(), observer, request(t, map[string]any{"requestId": "archive", "agentId": rec.ID}))
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || peer.attempts != 1 {
		t.Fatalf("did not reach committed cleanup: %+v %v attempts=%d", saved, err, peer.attempts)
	}
	for _, frame := range decodeRecordedMessages(t, observer) {
		message, _ := frame["message"].(map[string]any)
		if message["type"] == "rpc_error" {
			t.Errorf("committed archive triggered client rollback: %+v", message)
		}
	}
	ack := decodeLastSessionPayload(t, observer, "agent_archived")
	if ack["requestId"] != "archive" || ack["agentId"] != rec.ID || ack["archivedAt"] != *saved.ArchivedAt {
		t.Fatalf("wrong archive acknowledgment: %+v", ack)
	}
}

func TestCloseItemsIncludesCommittedAgentOnFailedClose(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "bulk-close", Cwd: t.TempDir()})
	peer := &retryArchiveCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	raw := request(t, map[string]any{"requestId": "close", "agentIds": []string{rec.ID}})
	srv.handleAgentParityOps(t.Context(), sink, "agent.close_items.request", raw)
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || peer.attempts != 1 {
		t.Fatalf("did not reach committed cleanup: %+v %v attempts=%d", saved, err, peer.attempts)
	}
	ack := decodeLastSessionPayload(t, sink, "agent.close_items.response")
	agents, _ := ack["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("committed agent missing from bulk reply: %+v", ack)
	}
	entry, _ := agents[0].(map[string]any)
	if entry["agentId"] != rec.ID || entry["archivedAt"] != *saved.ArchivedAt {
		t.Fatalf("wrong agent in bulk reply: %+v", entry)
	}
}

func TestImportJoinsFailedArchiveCloseBeforeRestoringAgent(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "import-close", Cwd: t.TempDir()})
	peer := &retryArchiveCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "archive"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close failure not reported: %v", err)
	}
	archived, err := srv.store.GetAgent(rec.ID)
	if err != nil || archived == nil || archived.ArchivedAt == nil {
		t.Fatalf("archive missing before import: %+v %v", archived, err)
	}
	restored, err := srv.reopenArchivedImport(t.Context(), *archived, nil)
	if err != nil || restored == nil || restored.ArchivedAt != nil || restored.ID != rec.ID {
		t.Fatalf("could not import archived session: %+v %v", restored, err)
	}
	if peer.attempts != 2 || peer.closes() != 1 {
		t.Fatalf("import bypassed failed cleanup: attempts=%d closes=%d", peer.attempts, peer.closes())
	}
}

type retryWorkspaceCloseSession struct {
	*recordingNativeSession
	attempts int
}

func (s *retryWorkspaceCloseSession) CloseAndWait() error {
	s.attempts++
	if s.attempts == 1 {
		return context.DeadlineExceeded
	}
	return s.recordingNativeSession.Close()
}

func TestWorkspaceArchiveRPCDoesNotRejectCommittedDirectoryOnFailedClose(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "directory-close", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := &retryWorkspaceCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	ack := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	saved, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || saved.ArchivedAt == nil || peer.attempts != 1 {
		t.Fatalf("did not reach cleanup after commit: %+v attempts=%d", saved, peer.attempts)
	}
	if ack["archivedAt"] != *saved.ArchivedAt || ack["error"] != nil || ack["canceled"] != false || ack["requiresConfirmation"] != false || ack["directoryLeftBehind"] != nil {
		t.Fatalf("committed directory archive triggered client rollback: %+v", ack)
	}
	undo := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID))
	if undo["accepted"] != true || peer.attempts != 2 || peer.closes() != 1 {
		t.Fatalf("Undo did not join the old writer: %+v attempts=%d closes=%d", undo, peer.attempts, peer.closes())
	}
}

func TestWorkspaceArchiveRPCUsesCommitStampAfterRegistryBecomesUnavailable(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "after-commit", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := newRecordingNativeSession()
	registry := filepath.Join(home, "projects", "workspaces.json")
	peer.onClose(func() error { return os.Rename(registry, registry+".saved") })
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	ack := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	if err := peer.closeHookFailure(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(registry+".saved", registry); err != nil {
		t.Fatal(err)
	}
	saved, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || saved.ArchivedAt == nil || ack["archivedAt"] != *saved.ArchivedAt || ack["error"] != nil || ack["canceled"] != false {
		t.Fatalf("lost durable archive stamp during cleanup: %+v, saved=%+v", ack, saved.ArchivedAt)
	}
}

func TestMCPArchiveRejectsCancellationBeforeCommit(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	runtime := &mcpServerRuntime{s: srv}
	blocked, result, err := runtime.mcpArchiveWorkspace(ctx, map[string]any{"workspaceId": ws.WorkspaceID})
	if !errors.Is(err, context.Canceled) || result != nil || blocked != nil {
		t.Fatalf("canceled archive returned a success: blocked=%v result=%+v error=%v", blocked, result, err)
	}
	if saved, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || saved.ArchivedAt != nil {
		t.Fatalf("canceled workspace archive changed the workspace: %+v", saved)
	}
}

func TestMCPArchiveCancellationDuringCloseKeepsCommitAndDirectory(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws.IsBySpaceOwnedDirectory = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "committed", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := newRecordingNativeSession()
	peer.onClose(func() error {
		cancel()
		return nil
	})
	attachRecordingSession(t, srv, rec, peer)
	runtime := &mcpServerRuntime{s: srv}
	blocked, result, err := runtime.mcpArchiveWorkspace(ctx, map[string]any{"workspaceId": ws.WorkspaceID, "force": true})
	if saved, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || saved.ArchivedAt == nil || peer.closes() != 1 || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("did not cancel after commit: %+v closes=%d ctx=%v", saved, peer.closes(), ctx.Err())
	}
	ids, _ := result["archivedAgentIds"].([]any)
	left, _ := result["directoryLeftBehind"].(map[string]any)
	if err != nil || blocked != nil || len(ids) != 1 || ids[0] != rec.ID || result["removedDirectory"] != false || left["path"] != ws.Cwd || !isDirectory(ws.Cwd) {
		t.Fatalf("cancellation lost the commit or the retained directory: blocked=%v result=%+v error=%v", blocked, result, err)
	}
}

func TestMCPWorkspaceArchiveRetainsManagedDirectoryOnFailedClose(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws.IsBySpaceOwnedDirectory = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "managed-close", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := &retryWorkspaceCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	runtime := &mcpServerRuntime{s: srv}
	blocked, result, err := runtime.mcpArchiveWorkspace(t.Context(), map[string]any{"workspaceId": ws.WorkspaceID, "force": true})
	left, _ := result["directoryLeftBehind"].(map[string]any)
	if err != nil || blocked != nil || result["removedDirectory"] != false || left["path"] != ws.Cwd || !isDirectory(ws.Cwd) {
		t.Fatalf("expected committed archive with retained directory, got %+v blocked=%v err=%v exists=%v", result, blocked, err, isDirectory(ws.Cwd))
	}
	if saved, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || saved.ArchivedAt == nil || peer.attempts != 1 {
		t.Fatalf("did not commit before cleanup: %+v attempts=%d", saved, peer.attempts)
	}
}

func TestWorkspaceArchiveDrainsFailedCloseBeforeUnarchive(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "workspace-close", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := &retryWorkspaceCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	const stamp = "2026-04-10T10:10:10Z"
	if _, err := srv.archiveWorkspaces(t.Context(), []string{ws.WorkspaceID}, stamp); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("workspace shutdown failure not reported: %v", err)
	}
	if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != stamp {
		t.Fatalf("lost committed archive: %+v, %v", saved, err)
	}
	reopened, err := srv.unarchiveAgent(t.Context(), rec.ID)
	if err != nil || reopened == nil || reopened.ArchivedAt != nil {
		t.Fatalf("could not restore after cleanup: %+v, %v", reopened, err)
	}
	if peer.attempts != 2 || peer.closes() != 1 {
		t.Fatalf("reopened before joining old workspace runtime: attempts=%d closes=%d", peer.attempts, peer.closes())
	}
	nativeCalls(t, peer.recordingNativeSession, []bool{true})
}

func TestProjectRemovePublishesCommitDespiteFailedProviderClose(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	project, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "remove-close", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := &retryWorkspaceCloseSession{recordingNativeSession: newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	sink := &recordingSink{}
	srv.handleProjectRemove(t.Context(), sink, request(t, map[string]any{"requestId": "remove", "projectId": project.ProjectID}))
	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 1 || projects[0].ArchivedAt == nil || peer.attempts != 1 {
		t.Fatalf("project removal did not reach post-commit shutdown: %+v %v attempts=%d", projects, err, peer.attempts)
	}
	requireProjectRemoveAccepted(t, decodeLastSessionPayload(t, sink, "project.remove.response"), ws.WorkspaceID)
	if frames := projectRemovalBroadcastFrames(t, observer, project.ProjectID); len(frames) != 1 {
		t.Fatalf("committed removal produced %d removal frames, want 1", len(frames))
	}
}

// The entire tree is durable by the time the first child closes. A later
// child's process can exit in that window and unregister its own runtime.
func TestArchivePublishesCommittedChildThatExitedDuringCascade(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	root := seedArchiveAgent(t, srv, store.AgentRecord{ID: "root", Cwd: t.TempDir()})
	child := seedArchiveAgent(t, srv, store.AgentRecord{ID: "child", Cwd: root.Cwd, Labels: map[string]string{ParentAgentIDLabel: root.ID}})
	leaf := seedArchiveAgent(t, srv, store.AgentRecord{ID: "leaf", Cwd: root.Cwd, Labels: map[string]string{ParentAgentIDLabel: child.ID}})
	childPeer, leafPeer := newRecordingNativeSession(), newRecordingNativeSession()
	attachRecordingSession(t, srv, child, childPeer)
	attachRecordingSession(t, srv, leaf, leafPeer)
	leafPeer.onClose(func() error {
		childPeer.Emit(map[string]any{"type": "process_exit"})
		return nil
	})
	observer := attachRecordingSink(srv)
	committed, err := srv.archiveAgentLifecycle(t.Context(), root.ID, "cascade")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := srv.store.GetAgent(child.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != *committed.Root.ArchivedAt {
		t.Fatalf("child was not archived with its parent: %+v %v", saved, err)
	}
	var updates, notices int
	for _, frame := range decodeRecordedMessages(t, observer) {
		message, _ := frame["message"].(map[string]any)
		payload, _ := message["payload"].(map[string]any)
		switch message["type"] {
		case "agent_update":
			agent, _ := payload["agent"].(map[string]any)
			if agent["id"] == child.ID && agent["archivedAt"] == *saved.ArchivedAt {
				updates++
			}
		case "agent_archived":
			if payload["agentId"] == child.ID && payload["archivedAt"] == *saved.ArchivedAt {
				notices++
			}
		}
	}
	if updates != 1 || notices != 1 {
		t.Errorf("committed child lost its archive notification: updates=%d notices=%d", updates, notices)
	}
	if committed.shutdownErr != nil || childPeer.closes() != 1 {
		t.Errorf("did not drain the exited child: closes=%d error=%v", childPeer.closes(), committed.shutdownErr)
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
