package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func sendArchiveOperation(t *testing.T, srv *Server, operation, id string) <-chan map[string]any {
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
	raw, err := json.Marshal(map[string]any{"type": operation, "workspaceId": id, "requestId": operation, "archiveRequestId": archiveOperation})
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
			gate := addTestClient(srv)
			defer removeTestClient(srv, gate)
			written := make(chan error, 1)
			write := sync.OnceFunc(func() {
				if tc.reopen {
					if _, _, err := srv.ensureWorkspaceForCwd(ws.Cwd); err != nil {
						written <- err
						return
					}
				}
				written <- os.WriteFile(file, []byte("new work"), 0o600)
			})
			gate.mu.Lock()
			gate.onText = func(raw string) {
				if strings.Contains(raw, `"kind":"remove"`) && strings.Contains(raw, `"type":"workspace_update"`) {
					write()
				}
			}
			gate.mu.Unlock()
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
	gate := addTestClient(srv)
	defer removeTestClient(srv, gate)
	undo := make(chan (<-chan map[string]any), 1)
	gate.mu.Lock()
	gate.onText = func(raw string) {
		if strings.Contains(raw, `"kind":"remove"`) && strings.Contains(raw, `"type":"workspace_update"`) {
			undo <- sendArchiveOperation(t, srv, "workspace.archive.undo.request", ws.WorkspaceID)
		}
	}
	gate.mu.Unlock()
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
	gate := addTestClient(srv)
	defer removeTestClient(srv, gate)
	var onRemove sync.Once
	responses := make(chan (<-chan map[string]any), 2)
	gate.mu.Lock()
	gate.onText = func(raw string) {
		if strings.Contains(raw, `"kind":"remove"`) && strings.Contains(raw, `"type":"workspace_update"`) {
			onRemove.Do(func() {
				responses <- sendArchiveOperation(t, srv, "workspace.recovery.restore.request", ws.WorkspaceID)
				responses <- sendArchiveOperation(t, srv, "workspace.archive.undo.request", ws.WorkspaceID)
			})
		}
	}
	gate.mu.Unlock()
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
