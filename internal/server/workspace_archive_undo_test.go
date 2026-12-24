package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func sendArchiveOperation(t *testing.T, srv *Server, operation, id string) <-chan map[string]any {
	t.Helper()
	return sendWorkspaceOperation(t, srv, operation, id, archiveOperation)
}

func sendWorkspaceOperation(t *testing.T, srv *Server, operation, id, archiveID string) <-chan map[string]any {
	t.Helper()
	result := make(chan map[string]any, 1)
	sink := &recordingSink{onText: func(raw string) {
		var envelope struct {
			Message struct {
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(raw), &envelope) == nil && envelope.Message.Payload["requestId"] == operation {
			result <- envelope.Message.Payload
		}
	}}
	raw, err := json.Marshal(map[string]any{"type": operation, "workspaceId": id, "requestId": operation, "archiveRequestId": archiveID})
	if err != nil {
		t.Fatal(err)
	}
	srv.handleSessionMessage(t.Context(), sink, raw)
	return result
}

func archiveResponse(t *testing.T, response <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case result := <-response:
		return result
	case <-time.After(10 * time.Second):
		t.Fatal("no workspace operation response")
		return nil
	}
}

// Archive publishes the removal after committing the records and before
// deleting the directory. Submit competing operations at that boundary.
func onWorkspaceRemoval(t *testing.T, srv *Server, id string, action func()) {
	t.Helper()
	gate := addTestClient(srv)
	t.Cleanup(func() { removeTestClient(srv, gate) })
	onRemove := sync.OnceFunc(action)
	gate.mu.Lock()
	defer gate.mu.Unlock()
	gate.onText = func(raw string) {
		var envelope struct {
			Message struct {
				Type    string
				Payload struct{ Kind, ID string }
			}
		}
		if json.Unmarshal([]byte(raw), &envelope) != nil {
			return
		}
		msg := envelope.Message
		if msg.Type == "workspace_update" && msg.Payload.Kind == "remove" && msg.Payload.ID == id {
			onRemove()
		}
	}
}

func TestUndoCannotCancelAnotherClientsArchive(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); r["error"] != nil {
		t.Fatal(r)
	}
	if err := srv.restoreWorkspace(t.Context(), ws.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"workspaceId": ws.WorkspaceID, "requestId": "newer"})
	sink := &recordingSink{}
	run := srv.handleWorkspaceMutation(t.Context(), sink, archiveOperation, raw)
	stale := sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID)
	run()
	for _, resp := range []<-chan map[string]any{stale, sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID)} {
		if result := archiveResponse(t, resp); result["accepted"] != false {
			t.Fatalf("stale Undo succeeded: %+v", result)
		}
	}
	if rec, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || rec.ArchivedAt == nil {
		t.Fatal("new archive was canceled")
	}
}

func TestUndoNestedWorkingDirectory(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	root := createTestWorktree(t, srv)
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, root, "add", "pkg/tracked")
	runGitOut(t, root, "commit", "-m", "nested")
	_, ws, err := srv.ensureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	branch := "feature/x"
	ws.Branch = &branch
	ws.Cwd = dir
	ws.WorktreeRoot = &root
	ws.Kind = "worktree"
	ws.IsBySpaceOwnedWorktree = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if result := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); result["error"] != nil || result["directoryLeftBehind"] != nil || isDirectory(root) {
		t.Fatalf("archive: %+v", result)
	}
	if result := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID)); result["accepted"] != true || !isDirectory(dir) {
		t.Fatalf("Undo: %+v", result)
	}
}

func TestArchiveWaiterKeepsCommitAfterFirstClientDisconnects(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "during-close", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd})
	peer := newRecordingNativeSession()
	peer.onClose(func() error {
		cancel()
		return nil
	})
	attachRecordingSession(t, srv, rec, peer)
	raw, err := json.Marshal(map[string]any{"workspaceId": ws.WorkspaceID, "requestId": "first"})
	if err != nil {
		t.Fatal(err)
	}
	run := srv.handleWorkspaceMutation(ctx, &recordingSink{}, archiveOperation, raw)
	second := sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)
	run()
	ack := archiveResponse(t, second)
	current, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || current.ArchivedAt == nil || !errors.Is(ctx.Err(), context.Canceled) || peer.closes() != 1 {
		t.Fatalf("first client did not disconnect after commit: %+v closes=%d ctx=%v", current, peer.closes(), ctx.Err())
	}
	if ack["canceled"] != false || ack["error"] != nil || ack["archivedAt"] != *current.ArchivedAt {
		t.Fatalf("second client was told to roll back a committed archive: %+v", ack)
	}
}

func TestArchiveWaiterHonorsMatchingUndoAfterCallerDisconnects(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	var undo <-chan map[string]any
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		disconnect()
		undo = sendWorkspaceOperation(t, srv, undoOperation, ws.WorkspaceID, "first")
	})
	raw, err := json.Marshal(map[string]any{"workspaceId": ws.WorkspaceID, "requestId": "first"})
	if err != nil {
		t.Fatal(err)
	}
	run := srv.handleWorkspaceMutation(ctx, &recordingSink{}, archiveOperation, raw)
	second := sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)
	run()
	if undo == nil || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("first client did not disconnect and request Undo at the committed removal")
	}
	if restored := archiveResponse(t, undo); restored["accepted"] != true || restored["error"] != nil {
		t.Fatalf("matching Undo was rejected: %+v", restored)
	}
	if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt != nil {
		t.Fatalf("workspace was not restored: %+v", current)
	}
	ack := archiveResponse(t, second)
	if ack["canceled"] != true || ack["error"] != nil || ack["archivedAt"] != nil {
		t.Fatalf("disconnect hid a matching Undo from the other caller: %+v", ack)
	}
}

func TestArchiveWaiterKeepsCommitWhenMatchingUndoFails(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A plain directory, unlike a worktree, cannot be recreated from a branch.
	var undo <-chan map[string]any
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		if err := os.Remove(ws.Cwd); err != nil {
			t.Fatal(err)
		}
		undo = sendWorkspaceOperation(t, srv, undoOperation, ws.WorkspaceID, "first")
	})
	run := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{ws.WorkspaceID}, false, "", "first")
	second := sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)
	result := run()
	if undo == nil {
		t.Fatal("no committed workspace removal")
	}
	if restored := archiveResponse(t, undo); restored["accepted"] != false || restored["error"] == nil {
		t.Fatalf("Undo of a missing directory should fail: %+v", restored)
	}
	current, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || current.ArchivedAt == nil || current.ArchiveRequestID != "first" {
		t.Fatalf("failed Undo lost the archive: %+v", current)
	}
	ack := archiveResponse(t, second)
	if result.canceled || result.err != nil || result.archivedAt == nil || *result.archivedAt != *current.ArchivedAt {
		t.Errorf("failed Undo told first client to roll back the archive: %+v", result)
	}
	if ack["canceled"] != false || ack["error"] != nil || ack["archivedAt"] != *current.ArchivedAt {
		t.Errorf("failed Undo told second client to roll back the archive: %+v", ack)
	}
}

func TestUndoTargetsLatestArchiveAfterQueuedRestore(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{ws.WorkspaceID}
	first := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, ids, false, "", "first")
	restore := srv.reserveWorkspaceOperation(t.Context(), restoreOperation, ids, false, "", "restore")
	second := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, ids, false, "", "second")
	undo := sendWorkspaceOperation(t, srv, undoOperation, ws.WorkspaceID, "second")
	if result := first(); result.err != nil || result.canceled || result.archivedAt == nil {
		t.Fatalf("first archive should commit: %+v", result)
	}
	if result := restore(); result.err != nil {
		t.Fatalf("restore failed: %+v", result)
	}
	if result := second(); result.err != nil || !result.canceled || result.archivedAt != nil {
		t.Fatalf("second archive should be canceled: %+v", result)
	}
	if ack := archiveResponse(t, undo); ack["accepted"] != true || ack["error"] != nil {
		t.Fatalf("earlier archive caused rejection of the latest Undo: %+v", ack)
	}
	if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt != nil {
		t.Fatalf("workspace was re-archived: %+v", current)
	}
}

func TestMCPArchiveYieldsToMatchingUndoAfterQueuedRestore(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws.IsBySpaceOwnedDirectory = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(ws.Cwd, "retained.txt")
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	responses := make(chan (<-chan map[string]any), 2)
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		committed, _ := srv.workspaceRecord(ws.WorkspaceID)
		responses <- sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)
		responses <- sendWorkspaceOperation(t, srv, undoOperation, ws.WorkspaceID, committed.ArchiveRequestID)
	})
	runtime := &mcpServerRuntime{s: srv}
	blocked, result, err := runtime.mcpArchiveWorkspace(t.Context(), map[string]any{"workspaceId": ws.WorkspaceID, "force": true})
	if !errors.Is(err, context.Canceled) || blocked != nil || result != nil {
		t.Errorf("MCP reported a canceled archive as committed: blocked=%v result=%+v err=%v", blocked, result, err)
	}
	for range 2 {
		select {
		case response := <-responses:
			if ack := archiveResponse(t, response); ack["accepted"] != true || ack["error"] != nil {
				t.Fatalf("restore or Undo failed: %+v", ack)
			}
		default:
			t.Fatal("missing queued recovery request")
		}
	}
	if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt != nil {
		t.Fatalf("Undo did not reactivate the workspace: %+v", current)
	}
	if body, err := os.ReadFile(file); err != nil || string(body) != "keep" {
		t.Fatalf("archive deleted a restored directory: body=%q err=%v", body, err)
	}
}

func TestMCPArchiveRejectsUndoOfEarlierActionDuringCleanup(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runtime := &mcpServerRuntime{s: srv}
	input := map[string]any{"workspaceId": ws.WorkspaceID, "force": true}
	if blocked, _, err := runtime.mcpArchiveWorkspace(t.Context(), input); blocked != nil || err != nil {
		t.Fatalf("first archive: blocked=%v err=%v", blocked, err)
	}
	first, ok := srv.workspaceRecord(ws.WorkspaceID)
	if !ok || first.ArchivedAt == nil || first.ArchiveRequestID == "" {
		t.Fatalf("missing original archive: %+v", first)
	}
	if restored := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); restored["accepted"] != true {
		t.Fatalf("restore: %v", restored)
	}
	// Queue an Undo for the first action as the next archive is being
	// broadcast. The old action must not cancel or reverse this commit.
	undo := make(chan (<-chan map[string]any), 1)
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		undo <- sendWorkspaceOperation(t, srv, undoOperation, ws.WorkspaceID, first.ArchiveRequestID)
	})
	if blocked, _, err := runtime.mcpArchiveWorkspace(t.Context(), input); blocked != nil || err != nil {
		t.Fatalf("second archive: blocked=%v err=%v", blocked, err)
	}
	select {
	case response := <-undo:
		if result := archiveResponse(t, response); result["accepted"] != false {
			t.Errorf("stale Undo canceled another MCP archive: %+v", result)
		}
	default:
		t.Fatal("no second workspace removal was broadcast")
	}
	if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt == nil || current.ArchiveRequestID == first.ArchiveRequestID {
		t.Errorf("new archive did not survive stale Undo: %+v", current)
	}
}

func TestMCPArchiveReportsCommittedAgentsAfterStoreBecomesUnavailable(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	live := seedArchiveAgent(t, srv, store.AgentRecord{ID: "active", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID})
	older := "2024-02-01T00:00:00Z"
	seedArchiveAgent(t, srv, store.AgentRecord{ID: "history", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID, ArchivedAt: &older})
	peer := newRecordingNativeSession()
	attachRecordingSession(t, srv, live, peer)
	block, restore := blockAgentStoreReads(t, home)
	peer.onClose(block)
	runtime := &mcpServerRuntime{s: srv}
	blocked, result, err := runtime.mcpArchiveWorkspace(t.Context(), map[string]any{"workspaceId": ws.WorkspaceID})
	if blocked != nil || err != nil || peer.closes() != 1 || peer.closeHookFailure() != nil {
		t.Fatalf("archive: blocked=%v err=%v closes=%d hook=%v", blocked, err, peer.closes(), peer.closeHookFailure())
	}
	restore()
	current, ok := srv.workspaceRecord(ws.WorkspaceID)
	agent, err := srv.store.GetAgent(live.ID)
	if !ok || current.ArchivedAt == nil || err != nil || agent == nil || agent.ArchivedAt == nil || *agent.ArchivedAt != *current.ArchivedAt {
		t.Fatalf("archive not committed: workspace=%+v agent=%+v err=%v", current, agent, err)
	}
	ids, ok := result["archivedAgentIds"].([]any)
	if !ok || len(ids) != 1 || ids[0] != live.ID {
		t.Fatalf("MCP lost committed agents: %+v", result)
	}
}

func TestMCPArchiveRechecksDirectoryBeforeRemoval(t *testing.T) {
	for _, tc := range []struct {
		name          string
		force, reopen bool
	}{
		{"reopened directory", true, true},
		{"new file after confirmation check", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAgentCreateTestServer(t)
			_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ws.IsBySpaceOwnedDirectory = true
			if err := srv.store.UpsertWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			// The remove broadcast follows commit but precedes physical deletion.
			// Opening the directory directly reactivates its existing workspace.
			file := filepath.Join(ws.Cwd, "new.txt")
			written := make(chan error, 1)
			onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
				if tc.reopen {
					if _, _, err := srv.ensureWorkspaceForCwd(ws.Cwd); err != nil {
						written <- err
						return
					}
				}
				written <- os.WriteFile(file, []byte("new work"), 0o600)
			})
			runtime := &mcpServerRuntime{s: srv}
			blocked, result, err := runtime.mcpArchiveWorkspace(t.Context(), map[string]any{"workspaceId": ws.WorkspaceID, "force": tc.force})
			if blocked != nil || err != nil {
				t.Fatalf("archive: blocked=%v err=%v", blocked, err)
			}
			select {
			case err := <-written:
				if err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("no workspace removal was broadcast")
			}
			if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || (current.ArchivedAt == nil) != tc.reopen {
				t.Fatalf("unexpected workspace state after archive: %+v", current)
			}
			body, readErr := os.ReadFile(file)
			left, _ := result["directoryLeftBehind"].(map[string]any)
			if result["removedDirectory"] != false || left["path"] != ws.Cwd || readErr != nil || string(body) != "new work" {
				t.Fatalf("MCP did not retain new work: result=%v body=%q error=%v", result, body, readErr)
			}
		})
	}
}

func TestUndoDuringWorkspaceRemovalPreservesCheckout(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	// Stop at the remove broadcast: local records are archived but physical
	// deletion has not begun. A second connection immediately asks for Undo.
	undo := make(chan (<-chan map[string]any), 1)
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		undo <- sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID)
	})
	result := archiveResponse(t, sendArchiveOperation(t, srv, "archive_workspace_request", ws.WorkspaceID))
	if result["canceled"] != true || result["error"] != nil {
		t.Fatalf("archive not canceled: %+v", result)
	}
	if restored := archiveResponse(t, <-undo); restored["accepted"] != true {
		t.Fatalf("undo: %+v", restored)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("worktree lost: %v", err)
	}
	if restored, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || restored.ArchivedAt != nil {
		t.Fatal("workspace still archived")
	}
}

func TestUndoSupersedesRestoreQueuedBehindArchive(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := t.TempDir()
	_, ws, err := srv.ensureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "active", Provider: "pi", WorkspaceID: ws.WorkspaceID, Cwd: dir, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	responses := make(chan (<-chan map[string]any), 2)
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() {
		responses <- sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)
		responses <- sendArchiveOperation(t, srv, undoOperation, ws.WorkspaceID)
	})
	result := archiveResponse(t, sendArchiveOperation(t, srv, "archive_workspace_request", ws.WorkspaceID))
	if result["canceled"] != true {
		t.Fatalf("not canceled: %+v", result)
	}
	for range 2 {
		if response := archiveResponse(t, <-responses); response["accepted"] != true {
			t.Fatalf("recovery rejected: %+v", response)
		}
	}
	if agent, err := srv.store.GetAgent("active"); err != nil || agent == nil || agent.ArchivedAt != nil {
		t.Fatalf("Undo left the session archived: %+v %v", agent, err)
	}
}

func TestUndoArchiveRestoresOnlyAgentsFromThatArchive(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	rec, _ := seedArchivedWorktree(t, srv)
	archived, _ := srv.workspaceRecord(rec.WorkspaceID)
	old := "2024-01-02T00:00:00Z"
	for id, stamp := range map[string]*string{"was-active": archived.ArchivedAt, "was-archived": &old} {
		if err := srv.store.UpsertAgent(store.AgentRecord{ID: id, Provider: "pi", WorkspaceID: rec.WorkspaceID, Cwd: rec.Cwd, LastStatus: "idle", ArchivedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	result := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.archive.undo.request", rec.WorkspaceID))
	if result["accepted"] != true || result["error"] != nil {
		t.Fatalf("undo rejected: %+v", result)
	}
	if _, err := os.Stat(rec.Cwd); err != nil {
		t.Fatalf("checkout not recovered: %v", err)
	}
	if ws, ok := srv.workspaceRecord(rec.WorkspaceID); !ok || ws.ArchivedAt != nil {
		t.Fatalf("workspace not restored: %+v", ws)
	}
	if current, err := srv.store.GetAgent("was-active"); err != nil || current == nil || current.ArchivedAt != nil {
		t.Fatalf("session not restored: %+v %v", current, err)
	}
	if previous, err := srv.store.GetAgent("was-archived"); err != nil || previous == nil || previous.ArchivedAt == nil || *previous.ArchivedAt != old {
		t.Fatalf("independently archived session changed: %+v %v", previous, err)
	}
}
