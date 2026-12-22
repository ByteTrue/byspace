//go:build !windows

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestMCPWorkspaceScriptToolsEndToEnd(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	cwd := t.TempDir()
	raw, _ := json.Marshal(map[string]any{"scripts": map[string]any{"dev": "sleep 30"}})
	if err := os.WriteFile(filepath.Join(cwd, "byspace.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	ws := store.WorkspaceRecord{WorkspaceID: "ws_script_mcp", ProjectID: "prj_script_mcp", Cwd: cwd, Kind: "directory", DisplayName: "script", CreatedAt: stamp, UpdatedAt: stamp}
	if err := srv.Store().UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	listRes, listed := callMCPTool(t, session, "list_workspace_scripts", map[string]any{"workspaceId": ws.WorkspaceID})
	if listRes.IsError {
		t.Fatalf("list_workspace_scripts failed: %s", mcpErrorText(listRes))
	}
	scripts := listed["scripts"].([]any)
	if len(scripts) != 1 {
		t.Fatalf("scripts = %+v", listed)
	}
	script := scripts[0].(map[string]any)
	if script["scriptName"] != "dev" || script["lifecycle"] != "stopped" {
		t.Fatalf("script row = %+v", script)
	}
	startRes, started := callMCPTool(t, session, "start_workspace_script", map[string]any{"workspaceId": ws.WorkspaceID, "scriptName": "dev"})
	if startRes.IsError {
		t.Fatalf("start_workspace_script failed: %s", mcpErrorText(startRes))
	}
	startedScript, _ := started["script"].(map[string]any)
	if startedScript["lifecycle"] != "running" {
		t.Fatalf("started script = %+v", started)
	}
	stopRes, stopped := callMCPTool(t, session, "stop_workspace_script", map[string]any{"workspaceId": ws.WorkspaceID, "scriptName": "dev"})
	if stopRes.IsError {
		t.Fatalf("stop_workspace_script failed: %s", mcpErrorText(stopRes))
	}
	stoppedScript, _ := stopped["script"].(map[string]any)
	if stoppedScript["lifecycle"] != "stopped" {
		t.Fatalf("stopped script = %+v", stopped)
	}
	// Stopping a non-running script is an error.
	stopAgain, _ := callMCPTool(t, session, "stop_workspace_script", map[string]any{"workspaceId": ws.WorkspaceID, "scriptName": "dev"})
	if !stopAgain.IsError {
		t.Fatalf("stopping stopped script must error: %+v", stopAgain)
	}
	missingRes, _ := callMCPTool(t, session, "list_workspace_scripts", map[string]any{"workspaceId": "ws_missing"})
	if !missingRes.IsError {
		t.Fatalf("missing workspace scripts must error: %+v", missingRes)
	}
}
