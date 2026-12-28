package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
)

func TestManagedDirectoryWorkspaceCreation(t *testing.T) {
	dir := t.TempDir()
	srv, ts, _, _ := newMCPToolTestServer(t, dir)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	endpoint := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	a := dialOpenSession(t, ctx, endpoint, "managed-a")
	b := dialOpenSession(t, ctx, endpoint, "managed-b")
	request := map[string]any{"type": "workspace.create.request", "requestId": "scratch", "source": map[string]any{"kind": "managed_directory"}}
	sendSessionFrame(t, ctx, a, request)
	sendSessionFrame(t, ctx, b, request)
	first := readUntilSessionType(t, ctx, a, "workspace.create.response", "")
	second := readUntilSessionType(t, ctx, b, "workspace.create.response", "")
	seen := map[string]bool{}
	for _, resp := range []map[string]any{first, second} {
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

func TestManagedDirectoryPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	srv := newIsolatedTestServer(t, dir)
	parent := filepath.Join(dir, "workspaces")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(parent, "keep")
	if err := os.WriteFile(sentinel, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, home.WorkspacesFile), 0700); err != nil {
		t.Fatal(err)
	}
	_, err := srv.commands().createWorkspace(t.Context(), workspaceCreateInput{Isolation: "managed"})
	if err == nil || !strings.Contains(err.Error(), filepath.Base(home.WorkspacesFile)) {
		t.Fatalf("expected registry error, got %v", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 || entries[0].Name() != "keep" {
		t.Fatalf("after failed create: %v, %v", entries, err)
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
