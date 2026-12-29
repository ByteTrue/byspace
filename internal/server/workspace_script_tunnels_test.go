package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceScriptTunnelOldExitDoesNotCloseRestartedGeneration(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The test executable has a shell-safe name. Find it just as the workspace
	// shell would find a CLI, even when the build directory contains spaces.
	t.Setenv("PATH", filepath.Dir(exe)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BYSPACE_TUNNEL_CLI_HELPER", "script-hold")
	dir := t.TempDir()
	raw, err := json.Marshal(map[string]any{
		"scripts": map[string]any{
			"web": map[string]any{"command": filepath.Base(exe), "type": "service"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	_, workspace, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	provider := &scriptTunnelPendingProvider{}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.stopWorkspaceScript(workspace.WorkspaceID, "web") })
	var listeners []net.Listener
	t.Cleanup(func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	})
	startGeneration := func() (map[string]any, net.Listener) {
		t.Helper()
		script, err := srv.startWorkspaceScript(context.Background(), workspace.WorkspaceID, "web")
		if err != nil {
			t.Fatal(err)
		}
		port := anyInt(script["port"])
		if port <= 0 {
			t.Fatalf("started service script has no port: %+v", script)
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, ln)
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()
		return script, ln
	}
	oldScript, oldListener := startGeneration()
	oldTerminalID, _ := oldScript["terminalId"].(string)
	if oldTerminalID == "" {
		t.Fatal("old script has no terminalId")
	}
	if _, err := srv.openWorkspaceScriptTunnel(context.Background(), workspace.WorkspaceID, "web", "script-test"); err != nil {
		t.Fatalf("open old generation tunnel: %v", err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "script-tunnel-generation-owner")
	hasExposure := func() bool {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "tunnel.exposures.list.request", "requestId": "list_script_exposures"})
		result := readUntilSessionType(t, ctx, ws, "tunnel.exposures.list.response", "")
		exposures, ok := result["exposures"].([]any)
		if !ok {
			t.Fatalf("list exposures: %+v", result)
		}
		for _, item := range exposures {
			exposure, _ := item.(map[string]any)
			if exposure["url"] == "https://script.example.test" {
				return true
			}
		}
		return false
	}
	if !hasExposure() {
		t.Fatal("old script exposure missing before terminal exit")
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":       "terminal.kill.request",
		"requestId":  "kill_old_generation",
		"terminalId": oldTerminalID,
	})
	if killed := readUntilSessionType(t, ctx, ws, "terminal.kill.response", ""); killed["success"] != true {
		t.Fatalf("kill old generation: %+v", killed)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "workspace.script.list.request", "requestId": "list_after_exit", "workspaceId": workspace.WorkspaceID})
		rows, _ := readUntilSessionType(t, ctx, ws, "workspace.script.list.response", "")["scripts"].([]any)
		if len(rows) != 1 {
			return false
		}
		row, _ := rows[0].(map[string]any)
		stopped := row["terminalId"] == oldTerminalID && row["lifecycle"] == "stopped"
		return stopped && !hasExposure()
	}, "old script exit")

	_ = oldListener.Close()

	newScript, _ := startGeneration()
	newTerminalID, _ := newScript["terminalId"].(string)
	if newTerminalID == "" || newTerminalID == oldTerminalID {
		t.Fatalf("new script terminalId = %q, old = %q; want a distinct generation", newTerminalID, oldTerminalID)
	}
	opened, err := srv.openWorkspaceScriptTunnel(context.Background(), workspace.WorkspaceID, "web", "script-test")
	if err != nil {
		t.Fatalf("open new generation tunnel: %v", err)
	}
	if tunnel, _ := opened["tunnel"].(map[string]any); tunnel == nil || tunnel["state"] != "ready" {
		t.Fatalf("new generation tunnel = %+v, want ready", opened)
	}
	provider.closed = false

	// Replay delayed cleanup from the old terminal after the replacement is ready.
	srv.closeWorkspaceScriptTunnelForTerminal(workspace.WorkspaceID, "web", oldTerminalID)

	snapshot := srv.workspaceScriptSnapshot(workspace.WorkspaceID, "web")
	tunnel, _ := snapshot["tunnel"].(map[string]any)
	if tunnel == nil || tunnel["state"] != "ready" || tunnel["url"] != "https://script.example.test" {
		t.Fatalf("old generation exit disturbed new generation tunnel: %+v", snapshot)
	}
	if !hasExposure() {
		t.Fatal("old generation exit closed the restarted generation exposure")
	}
	if provider.closed {
		t.Fatal("old generation exit closed the restarted generation provider handle")
	}

	srv.stopWorkspaceScript(workspace.WorkspaceID, "web")
	if hasExposure() {
		t.Fatal("stopping the current generation did not close its tunnel")
	}
	if !provider.closed {
		t.Fatal("stopping the current generation did not close its provider handle")
	}
}
