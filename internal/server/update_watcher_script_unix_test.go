//go:build !windows

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

// Workspace scripts cannot start on Windows: the pinned go-pty resolves a bare shell name against
// the script's directory, so the PowerShell invocation is never found. Until that is fixed the
// running-script clause of the busy definition is exercised on the platforms where a script runs.

// seedScriptWorkspace stores a workspace whose byspace.json defines one long-running, silent
// script.
func seedScriptWorkspace(t *testing.T, srv *Server) string {
	t.Helper()
	cwd := t.TempDir()
	raw, err := json.Marshal(map[string]any{"scripts": map[string]any{"dev": "sleep 30"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "byspace.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	ws := store.WorkspaceRecord{
		WorkspaceID: "ws_script",
		ProjectID:   "prj_script",
		Cwd:         cwd,
		Kind:        "directory",
		DisplayName: "script",
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
	}
	if err := srv.Store().UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	return ws.WorkspaceID
}

// requestWorkspaceScript starts or stops one workspace script and returns its snapshot.
func requestWorkspaceScript(t *testing.T, ctx context.Context, ws *websocket.Conn, requestType, responseType, workspaceID, name string) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":        requestType,
		"requestId":   "req_script",
		"workspaceId": workspaceID,
		"scriptName":  name,
	})
	resp := readUntilSessionType(t, ctx, ws, responseType, "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("%s failed: %s", requestType, errText)
	}
	script, _ := resp["script"].(map[string]any)
	if script == nil {
		t.Fatalf("%s returned no script: %+v", requestType, resp)
	}
	return script
}

// A running workspace script is work in progress, however quiet it is.
func TestIdleWatcherWaitsWhileAWorkspaceScriptIsRunning(t *testing.T) {
	startUpdateFeed(t, "0.20.3", []byte("new-binary-0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	workspaceID := seedScriptWorkspace(t, srv)
	started := requestWorkspaceScript(t, ctx, ws, "workspace.script.start.request", "workspace.script.start.response", workspaceID, "dev")
	if started["lifecycle"] != "running" {
		t.Fatalf("the script did not start: %+v", started)
	}
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	stopped := requestWorkspaceScript(t, ctx, ws, "workspace.script.stop.request", "workspace.script.stop.response", workspaceID, "dev")
	if stopped["lifecycle"] != "stopped" {
		t.Fatalf("the script did not stop: %+v", stopped)
	}
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}
