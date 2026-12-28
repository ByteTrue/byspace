package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

func createManagedPair(t *testing.T, endpoint string) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := dialOpenSession(t, ctx, endpoint, "managed-a")
	b := dialOpenSession(t, ctx, endpoint, "managed-b")
	request := map[string]any{"type": "workspace.create.request", "requestId": "scratch", "source": map[string]any{"kind": "managed_directory"}}
	sendSessionFrame(t, ctx, a, request)
	sendSessionFrame(t, ctx, b, request)
	first := readUntilSessionType(t, ctx, a, "workspace.create.response", "")
	second := readUntilSessionType(t, ctx, b, "workspace.create.response", "")
	return []map[string]any{first, second}
}

func TestManagedDirectoryWorkspaceCreation(t *testing.T) {
	dir := t.TempDir()
	srv := newIsolatedTestServer(t, dir)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	responses := createManagedPair(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "reload")
	seen := map[string]bool{}
	for _, resp := range responses {
		ws, ok := resp["workspace"].(map[string]any)
		if !ok || resp["error"] != nil {
			t.Fatalf("managed create: %+v", resp)
		}
		id, _ := ws["id"].(string)
		cwd := filepath.Join(dir, "workspaces", id)
		if id == "" || seen[id] || ws["workspaceDirectory"] != cwd || ws["projectId"] != "" {
			t.Fatalf("unexpected managed workspace: %+v", ws)
		}
		seen[id] = true
		if _, current, err := srv.store.EnsureWorkspaceForCwd(cwd); err != nil || current.WorkspaceID != id || current.ProjectID != "" {
			t.Fatalf("agent lookup: %+v, err = %v", current, err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "note"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sendSessionFrame(t, ctx, a, map[string]any{"type": "workspace.list.request", "requestId": "reload"})
	listed := readUntilSessionType(t, ctx, a, "workspace.list.response", "")
	entries, _ := listed["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("listed: %+v", listed)
	}
	for _, entry := range entries {
		ws := entry.(map[string]any)
		id := ws["id"].(string)
		content, err := os.ReadFile(filepath.Join(ws["workspaceDirectory"].(string), "note"))
		if !seen[id] || err != nil || string(content) != id {
			t.Fatalf("unexpected listing: %+v, %v", ws, err)
		}
		delete(seen, id)
	}
	if len(seen) != 0 {
		t.Fatalf("missing workspaces: %v", seen)
	}
	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 0 {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}
}

func TestManagedDirectoryInsideCheckout(t *testing.T) {
	checkout := t.TempDir()
	gitInit(t, checkout)
	dir := filepath.Join(checkout, ".dev", "byspace-home")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, dir)
	if _, _, err := srv.store.CreateWorkspaceForDirectory(checkout, ""); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		created, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"})
		if err != nil {
			t.Fatal(err)
		}
		ws := created.Workspace
		if next, _ := reconcileWorkspacePlacement(t.Context(), ws); next.Kind != "directory" || next.Branch != nil || next.WorktreeRoot != nil || next.ProjectID != "" {
			t.Fatalf("inherited enclosing checkout: %+v", next)
		}
		if _, _, err := srv.store.CreateWorkspaceForDirectory(ws.Cwd, ""); err == nil {
			t.Fatal("managed directory was opened twice")
		}
	}
	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}
}

func TestManagedDirectoryPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	srv := newIsolatedTestServer(t, dir)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	// Reject only the first atomic workspace write. Both public requests use the
	// same registry, so either client may receive the failure.
	failed := make(chan string, 1)
	intercepted := false
	srv.store.SetAtomicWriter(func(filename string, data []byte, mode os.FileMode) error {
		if !intercepted && filepath.Base(filename) == filepath.Base(home.WorkspacesFile) {
			var records []store.WorkspaceRecord
			if err := json.Unmarshal(data, &records); err != nil {
				return err
			}
			if len(records) == 1 && records[0].IsManagedDirectory() {
				intercepted = true
				failed <- records[0].Cwd
				return errors.New("workspace registry unavailable")
			}
		}
		return home.WriteAtomic(filename, data, mode)
	})
	replies := createManagedPair(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws")
	var kept string
	for _, resp := range replies {
		if resp["error"] == "workspace registry unavailable" && resp["workspace"] == nil {
			continue
		}
		ws, ok := resp["workspace"].(map[string]any)
		if !ok || kept != "" || resp["error"] != nil {
			t.Fatalf("expected one success and one write failure: %+v", replies)
		}
		kept = ws["workspaceDirectory"].(string)
	}
	select {
	case discarded := <-failed:
		if _, err := os.Lstat(discarded); !os.IsNotExist(err) {
			t.Fatalf("failed allocation remains: %v", err)
		}
	default:
		t.Fatal("did not intercept a workspace write")
	}
	records, err := srv.store.ListWorkspaces()
	if err != nil || len(records) != 1 || records[0].Cwd != kept {
		t.Fatalf("surviving workspaces: %+v, err=%v", records, err)
	}
	if info, err := os.Stat(kept); err != nil || !info.IsDir() {
		t.Fatalf("lost concurrent allocation: %v", err)
	}
}

func TestManagedDirectoryRollbackKeepsUserFiles(t *testing.T) {
	for _, scenario := range []string{"populated", "replaced"} {
		t.Run(scenario, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			var note string
			srv.store.SetAtomicWriter(func(filename string, data []byte, mode os.FileMode) error {
				if filepath.Base(filename) != filepath.Base(home.WorkspacesFile) {
					return home.WriteAtomic(filename, data, mode)
				}
				var records []store.WorkspaceRecord
				if err := json.Unmarshal(data, &records); err != nil {
					return err
				}
				leaf := records[0].Cwd
				note = filepath.Join(leaf, "note")
				if scenario == "replaced" {
					if err := os.Rename(leaf, leaf+".original"); err != nil {
						return err
					}
					note = leaf
				}
				if err := os.WriteFile(note, []byte("keep"), 0600); err != nil {
					return err
				}
				return errors.New("write failed")
			})
			if _, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"}); err == nil {
				t.Fatal("accepted failed workspace write")
			}
			if content, err := os.ReadFile(note); err != nil || string(content) != "keep" {
				t.Fatalf("lost user file: %q, %v", content, err)
			}
		})
	}
}

func testManagedDirectoryRejectsLinkedParent(t *testing.T, link func(*testing.T, string, string)) {
	dir := t.TempDir()
	srv := newIsolatedTestServer(t, dir)
	external := t.TempDir()
	link(t, filepath.Join(dir, "workspaces"), external)
	if _, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"}); err == nil {
		t.Fatal("claimed directory in linked parent")
	}
	if entries, err := os.ReadDir(external); err != nil || len(entries) != 0 {
		t.Fatalf("external directory: %v, %v", entries, err)
	}
}
