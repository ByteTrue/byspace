package server

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMCPManagedWorkspaceCreateBroadcasts verifies that the MCP workspace creation path
// commits through the shared workspace command and leaves the same workspace_update
// notification as a WebSocket-created workspace. A broadcast is a notification, not the
// command result, so the MCP caller still receives its structured summary.
func TestMCPManagedWorkspaceCreateBroadcasts(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	observer := dialOpenSession(t, ctx, wsURL, "workspace-observer")
	sendSessionFrame(t, ctx, observer, map[string]any{
		"type": "fetch_workspaces_request", "requestId": "subscribe-workspaces",
		"subscribe": map[string]any{"subscriptionId": "workspace-observer-sub"},
	})
	readUntilSessionType(t, ctx, observer, "fetch_workspaces_response", "")
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	res, created := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "managed", "title": "Shared Command Workspace",
	})
	if res.IsError {
		t.Fatalf("create_workspace failed: %s %s", mcpErrorText(res), srv.serverID)
	}
	workspaceID, _ := created["workspaceId"].(string)
	if workspaceID == "" {
		t.Fatalf("create_workspace = %+v", created)
	}

	readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
	defer readCancel()
	for {
		_, data, err := observer.Read(readCtx)
		if err != nil {
			t.Fatalf("managed workspace create did not broadcast workspace_update: %v", err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Type != "session" {
			continue
		}
		if envelope.Message.Type != "workspace_update" {
			continue
		}
		workspace, _ := envelope.Message.Payload["workspace"].(map[string]any)
		if workspace["id"] == workspaceID {
			return
		}
	}
}

// TestMCPToolsUseSharedCommandQueryPorts is the structural guard for the migration in #417.
// It fails if an MCP tool handler goes back to synthesizing WebSocket session messages,
// receiving broadcasts through a capture sink, or writing the Server store/runtime maps
// directly instead of calling the shared command/query ports.
func TestMCPToolsUseSharedCommandQueryPorts(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	mcpToolFiles := map[string]bool{
		"mcp_server_tools.go":     true,
		"mcp_server_agents.go":    true,
		"mcp_server_workspace.go": true,
		"mcp_server_providers.go": true,
		"mcp_server_terminals.go": true,
		"mcp_server_scripts.go":   true,
		"mcp_server_schedules.go": true,
	}
	removedSymbols := map[string]bool{
		"mcpCaptureSink":              true,
		"mcpCaptureSinks":             true,
		"mcpCapturedMessage":          true,
		"mcpRPCOptions":               true,
		"invokeRPC":                   true,
		"invokeRPCWithOptions":        true,
		"mcpToolTransform":            true,
		"mcpMessageExpectsNoResponse": true,
		"mcpMessageIsAsync":           true,
	}
	directServerState := map[string]bool{
		"store":            true,
		"schedules":        true,
		"agents":           true,
		"terminals":        true,
		"workspaceScripts": true,
		"connectedHosts":   true,
	}
	forbiddenToolCalls := map[string]bool{
		"handleSessionMessage":               true,
		"createWorkspaceForDirectory":        true,
		"createWorktreeWorkspaceWithProject": true,
		"startWorkspaceScript":               true,
		"stopWorkspaceScript":                true,
		"workspaceScriptSnapshot":            true,
		"workspaceScriptsPayload":            true,
		"newWorkspaceOperation":              true,
		"queueWorkspaceOperation":            true,
	}

	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", name, parseErr)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			ident, ok := node.(*ast.Ident)
			if ok && removedSymbols[ident.Name] {
				t.Errorf("%s still references removed simulation symbol %q", name, ident.Name)
			}
			sel, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			base := selectorBaseName(sel.X)
			if mcpToolFiles[name] && (base == "s" || base == "r" || strings.HasSuffix(base, ".s")) {
				if directServerState[sel.Sel.Name] {
					t.Errorf("%s accesses Server.%s directly; use the shared command/query port", name, sel.Sel.Name)
				}
				if forbiddenToolCalls[sel.Sel.Name] {
					t.Errorf("%s calls Server.%s directly; use the shared command/query port", name, sel.Sel.Name)
				}
			}
			if mcpToolFiles[name] && sel.Sel.Name == "handleSessionMessage" {
				t.Errorf("%s synthesizes a WebSocket session message via handleSessionMessage", name)
			}
			if mcpToolFiles[name] && sel.Sel.Name == "mcpCaptureSink" {
				t.Errorf("%s uses a broadcast capture sink", name)
			}
			return true
		})
	}
}

func selectorBaseName(expr ast.Expr) string {
	switch typed := expr.(type) {
	case *ast.Ident:
		return typed.Name
	case *ast.SelectorExpr:
		return selectorBaseName(typed.X) + "." + typed.Sel.Name
	}
	return ""
}
