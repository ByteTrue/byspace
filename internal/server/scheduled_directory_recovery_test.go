package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestScheduledDirectoryRecovery(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	gitInit(t, home)
	srv := newIsolatedTestServer(t, home)
	owner := directorySourceCase{managed: true}.create(t, srv)
	if _, _, err := srv.ensureWorkspaceForCwd(home); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(owner.Cwd, "note")
	if err := os.WriteFile(note, []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	a := runDirectorySchedule(t, srv, directoryRun{cwd: owner.Cwd})
	b := runDirectorySchedule(t, srv, directoryRun{cwd: owner.Cwd})
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	srv = newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	client := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "undo")
	archiveScheduledDirectory(t, ctx, client, a.WorkspaceID)
	sendSessionFrame(t, ctx, client, map[string]any{"type": "workspace.recovery.inspect.request", "requestId": "inspect", "workspaceId": a.WorkspaceID})
	response := readSessionResponseForRequest(t, ctx, client, "workspace.recovery.inspect.response", "inspect")
	state, _ := response["state"].(map[string]any)
	if state["action"] != "unarchive" {
		t.Fatalf("expected unarchive: %+v", response)
	}
	sendSessionFrame(t, ctx, client, map[string]any{"type": "workspace.archive.undo.request", "requestId": "undo", "archiveRequestId": "archive-run", "workspaceId": a.WorkspaceID})
	undo := readSessionResponseForRequest(t, ctx, client, "workspace.archive.undo.response", "undo")
	if undo["accepted"] != true {
		t.Fatalf("undo: %+v", undo)
	}
	for _, ws := range []store.WorkspaceRecord{owner, a, b} {
		saved := workspaceByID(t, srv, ws.WorkspaceID)
		if saved.ArchivedAt != nil || saved.Cwd != owner.Cwd || saved.ScheduledRunID != ws.ScheduledRunID || saved.IsManagedDirectory() != (ws.WorkspaceID == owner.WorkspaceID) {
			t.Fatalf("changed identity or ownership: %+v", saved)
		}
	}
	for _, ws := range []store.WorkspaceRecord{a, b} {
		agents, err := srv.store.ListByWorkspace(ws.WorkspaceID)
		if err != nil || len(agents) != 1 || agents[0].ArchivedAt != nil || agents[0].Labels["byspace.schedule-run"] != ws.ScheduledRunID {
			t.Fatalf("unexpected agents: %+v %v", agents, err)
		}
	}
	if data, err := os.ReadFile(note); err != nil || string(data) != "shared" {
		t.Fatalf("shared file %q: %v", data, err)
	}
}

func TestScheduledDirectoryRecoveryRefusesReplacement(t *testing.T) {
	testSharedRunReplacement(t, func(t *testing.T, path string) string {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	})
}

func testSharedRunReplacement(t *testing.T, replace func(*testing.T, string) string) {
	t.Helper()
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	owner := directorySourceCase{managed: true}.create(t, srv)
	run := runDirectorySchedule(t, srv, directoryRun{cwd: owner.Cwd})
	id := run.WorkspaceID
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, id)); r["archivedAt"] == nil {
		t.Fatal(r)
	}
	state := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", id))["state"].(map[string]any)
	if state["action"] != "unarchive" {
		t.Fatal(state)
	}
	archived := workspaceByID(t, srv, id)
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(owner.Cwd, owner.Cwd+"-original"); err != nil {
		t.Fatal(err)
	}
	srv = newIsolatedTestServer(t, home)
	refused := func() {
		t.Helper()
		state := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", id))["state"].(map[string]any)
		if state["reason"] != "workspace_directory_missing" {
			t.Fatal(state)
		}
		if r := restoreWithAction(t, srv, id, "unarchive"); r["accepted"] != false || r["error"] == nil {
			t.Fatal(r)
		}
		if r := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, id)); r["accepted"] != false || r["error"] == nil {
			t.Fatal(r)
		}
		if _, _, err := srv.store.RestoreWorkspace(archived); err == nil {
			t.Fatal("store accepted changed directory")
		}
		agents, err := srv.store.ListByWorkspace(id)
		if err != nil || len(agents) != 1 || agents[0].ArchivedAt == nil {
			t.Fatalf("unexpected agents: %+v %v", agents, err)
		}
		if workspaceByID(t, srv, id).ArchivedAt == nil {
			t.Fatal("run became active")
		}
	}
	refused()
	if _, err := os.Lstat(owner.Cwd); !os.IsNotExist(err) {
		t.Fatalf("directory recreated: %v", err)
	}
	target := replace(t, owner.Cwd)
	note := filepath.Join(target, "keep")
	if err := os.WriteFile(note, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	refused()
	if data, err := os.ReadFile(filepath.Join(owner.Cwd, "keep")); err != nil || string(data) != "unrelated" {
		t.Fatalf("replacement changed: %q %v", data, err)
	}
}

func TestScheduledDirectoryUndoRollsBackAgent(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	root := t.TempDir()
	srv := newIsolatedTestServer(t, root)
	owner := directorySourceCase{managed: true}.create(t, srv)
	run := runDirectorySchedule(t, srv, directoryRun{cwd: owner.Cwd})
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, run.WorkspaceID)); r["archivedAt"] == nil {
		t.Fatal(r)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	srv = newIsolatedTestServer(t, root)
	agents, err := srv.store.ListByWorkspace(run.WorkspaceID)
	if err != nil || len(agents) != 1 || agents[0].ArchivedAt == nil {
		t.Fatal("expected archived run Agent", err)
	}
	before := agents[0]
	swapped := false
	srv.store.SetAtomicWriter(func(path string, data []byte, mode os.FileMode) error {
		if !swapped && filepath.Base(path) == before.ID+".json" {
			if err := os.Rename(owner.Cwd, owner.Cwd+"-old"); err != nil {
				return err
			}
			if err := os.Mkdir(owner.Cwd, 0700); err != nil {
				return err
			}
			swapped = true
		}
		return home.WriteAtomic(path, data, mode)
	})
	result := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, run.WorkspaceID))
	if !swapped || result["accepted"] != false || result["error"] == nil {
		t.Fatalf("swapped=%v undo=%v", swapped, result)
	}
	saved, err := srv.store.GetAgent(before.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != *before.ArchivedAt {
		t.Fatalf("failed Undo changed the archived Agent: %v", err)
	}
	if workspaceByID(t, srv, run.WorkspaceID).ArchivedAt == nil {
		t.Fatal("activated run on replacement")
	}
}

func TestScheduledDirectoryUndoRefusesUnreadableAgent(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	root := t.TempDir()
	srv := newIsolatedTestServer(t, root)
	owner := directorySourceCase{managed: true}.create(t, srv)
	run := runDirectorySchedule(t, srv, directoryRun{cwd: owner.Cwd})
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, run.WorkspaceID)); r["archivedAt"] == nil {
		t.Fatal(r)
	}
	archived := workspaceByID(t, srv, run.WorkspaceID)
	if len(archived.RunArchiveAgentIDs) != 1 {
		t.Fatal("missing archived Agent")
	}
	path := filepath.Join(root, "agents", store.ProjectDirNameFromCwd(owner.Cwd), archived.RunArchiveAgentIDs[0]+".json")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	result := archiveResponse(t, sendArchiveOperation(t, srv, undoOperation, run.WorkspaceID))
	if result["accepted"] != false || result["error"] == nil {
		t.Fatalf("Undo skipped an unreadable Agent: %+v", result)
	}
	if workspaceByID(t, srv, run.WorkspaceID).ArchivedAt == nil {
		t.Fatal("Undo partially committed")
	}
}
