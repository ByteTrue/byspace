package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/store"
)

type queryErrorTestEnv struct {
	srv  *Server
	home string
	ctx  context.Context
	ws   *websocket.Conn
	mcp  *mcp.ClientSession
}

func newQueryErrorTestEnv(t *testing.T, home string) *queryErrorTestEnv {
	t.Helper()
	srv, ts, token, _ := newMCPToolTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "query-error-ws")
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	t.Cleanup(closeSession)
	return &queryErrorTestEnv{srv: srv, home: home, ctx: ctx, ws: ws, mcp: session}
}

func (e *queryErrorTestEnv) wsResponse(t *testing.T, requestID string, message map[string]any, wantType string) map[string]any {
	t.Helper()
	sendSessionFrame(t, e.ctx, e.ws, message)
	kind, payload := readSessionResponseForTestRequest(t, e.ctx, e.ws, requestID)
	if kind != wantType {
		t.Fatalf("%s response = %s %+v, want %s", requestID, kind, payload, wantType)
	}
	return payload
}

func (e *queryErrorTestEnv) wsRPCError(t *testing.T, requestID string, message map[string]any) map[string]any {
	t.Helper()
	requestType, _ := message["type"].(string)
	sendSessionFrame(t, e.ctx, e.ws, message)
	kind, payload := readSessionResponseForTestRequest(t, e.ctx, e.ws, requestID)
	if kind != "rpc_error" {
		t.Fatalf("%s response = %s %+v, want correlated rpc_error", requestID, kind, payload)
	}
	if payload["requestId"] != requestID || payload["requestType"] != requestType {
		t.Fatalf("%s rpc_error correlation = %+v, want requestType %s", requestID, payload, requestType)
	}
	code, _ := payload["code"].(string)
	messageText, _ := payload["error"].(string)
	if strings.TrimSpace(code) == "" || strings.TrimSpace(messageText) == "" {
		t.Fatalf("%s rpc_error missing code or error: %+v", requestID, payload)
	}
	return payload
}

func (e *queryErrorTestEnv) mcpToolError(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	result, _ := callMCPTool(t, e.mcp, name, args)
	if !result.IsError {
		t.Fatalf("MCP %s succeeded, want an error", name)
	}
	text := strings.ToLower(mcpErrorText(result))
	if strings.TrimSpace(text) == "" {
		t.Fatalf("MCP %s returned an empty error", name)
	}
	return text
}

func writeCorruptHomeJSON(t *testing.T, home, relativePath string) {
	t.Helper()
	path := filepath.Join(home, relativePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireMCPErrorMentions(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Fatalf("MCP error %q does not mention %q", text, want)
	}
}

func TestQueryPortsHandleMissingStoreWithoutErrors(t *testing.T) {
	env := newQueryErrorTestEnv(t, t.TempDir())

	workspaces := env.wsResponse(t, "missing_ws_list", map[string]any{
		"type": "workspace.list.request", "requestId": "missing_ws_list",
	}, "workspace.list.response")
	if entries, _ := workspaces["entries"].([]any); len(entries) != 0 {
		t.Fatalf("missing workspace registry entries = %+v", entries)
	}
	agents := env.wsResponse(t, "missing_agent_list", map[string]any{
		"type": "agent.list.request", "requestId": "missing_agent_list",
	}, "agent.list.response")
	if entries, _ := agents["entries"].([]any); len(entries) != 0 {
		t.Fatalf("missing agent directory entries = %+v", entries)
	}
	projects := env.wsResponse(t, "missing_project_list", map[string]any{
		"type": "project.list.request", "requestId": "missing_project_list",
	}, "project.list.response")
	if entries, _ := projects["projects"].([]any); len(entries) != 0 {
		t.Fatalf("missing project registry entries = %+v", entries)
	}

	workspaceResult, workspaceOut := callMCPTool(t, env.mcp, "list_workspaces", map[string]any{})
	if workspaceResult.IsError || workspaceOut["totalCount"] != float64(0) {
		t.Fatalf("MCP list_workspaces on missing registry = %+v %s", workspaceOut, mcpErrorText(workspaceResult))
	}
	agentResult, agentOut := callMCPTool(t, env.mcp, "list_agents", map[string]any{})
	if agentResult.IsError || agentOut["totalCount"] != float64(0) {
		t.Fatalf("MCP list_agents on missing directory = %+v %s", agentOut, mcpErrorText(agentResult))
	}

	inspectResult, _ := callMCPTool(t, env.mcp, "inspect_workspace", map[string]any{"workspaceId": "wks_missing"})
	if !inspectResult.IsError || !strings.Contains(strings.ToLower(mcpErrorText(inspectResult)), "not found") {
		t.Fatalf("MCP inspect_workspace missing = %s", mcpErrorText(inspectResult))
	}
	scriptResult, _ := callMCPTool(t, env.mcp, "list_workspace_scripts", map[string]any{"workspaceId": "wks_missing"})
	if !scriptResult.IsError || !strings.Contains(strings.ToLower(mcpErrorText(scriptResult)), "not found") {
		t.Fatalf("MCP list_workspace_scripts missing = %s", mcpErrorText(scriptResult))
	}

	scripts := env.wsResponse(t, "missing_script_list", map[string]any{
		"type": "workspace.script.list.request", "requestId": "missing_script_list",
		"workspaceId": "wks_missing",
	}, "workspace.script.list.response")
	if entries, _ := scripts["scripts"].([]any); len(entries) != 0 {
		t.Fatalf("missing workspace scripts = %+v", entries)
	}
	terminals := env.wsResponse(t, "missing_terminal_list", map[string]any{
		"type": "terminal.list.request", "requestId": "missing_terminal_list",
		"workspaceId": "wks_missing",
	}, "terminal.list.response")
	if entries, _ := terminals["terminals"].([]any); len(entries) != 0 {
		t.Fatalf("missing workspace terminals = %+v", entries)
	}
}

func TestQueryPortsSurfaceCorruptWorkspaceRegistry(t *testing.T) {
	env := newQueryErrorTestEnv(t, t.TempDir())
	writeCorruptHomeJSON(t, env.home, filepath.Join("projects", "workspaces.json"))

	workspaceError := env.wsRPCError(t, "corrupt_ws_list", map[string]any{
		"type": "workspace.list.request", "requestId": "corrupt_ws_list",
	})
	if message, _ := workspaceError["error"].(string); !strings.Contains(message, "workspaces.json") {
		t.Fatalf("workspace list error = %q, want workspaces.json parse failure", message)
	}
	requireMCPErrorMentions(t, env.mcpToolError(t, "list_workspaces", map[string]any{}), "workspaces.json")
	requireMCPErrorMentions(t, env.mcpToolError(t, "list_agents", map[string]any{}), "workspaces.json")

	scriptError := env.wsRPCError(t, "corrupt_script_list", map[string]any{
		"type": "workspace.script.list.request", "requestId": "corrupt_script_list",
		"workspaceId": "wks_any",
	})
	if message, _ := scriptError["error"].(string); !strings.Contains(message, "workspaces.json") {
		t.Fatalf("script list error = %q, want workspaces.json parse failure", message)
	}
	requireMCPErrorMentions(t, env.mcpToolError(t, "list_workspace_scripts", map[string]any{"workspaceId": "wks_any"}), "workspaces.json")

	terminalError := env.wsRPCError(t, "corrupt_terminal_list", map[string]any{
		"type": "terminal.list.request", "requestId": "corrupt_terminal_list",
		"workspaceId": "wks_any",
	})
	if message, _ := terminalError["error"].(string); !strings.Contains(message, "workspaces.json") {
		t.Fatalf("terminal list error = %q, want workspaces.json parse failure", message)
	}

	inspectError := env.mcpToolError(t, "inspect_workspace", map[string]any{"workspaceId": "wks_any"})
	requireMCPErrorMentions(t, inspectError, "workspaces.json")
	if strings.Contains(inspectError, "not found") {
		t.Fatalf("corrupt workspace registry was reported as missing: %q", inspectError)
	}
	requireMCPErrorMentions(t, env.mcpToolError(t, "archive_workspace", map[string]any{
		"workspaceId": "wks_any", "force": true,
	}), "workspaces.json")
}

func TestQueryPortsSurfaceCorruptProjectRegistry(t *testing.T) {
	env := newQueryErrorTestEnv(t, t.TempDir())
	_, workspace, err := env.srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	agentCwd := t.TempDir()
	if err := env.srv.Store().UpsertAgent(store.AgentRecord{
		ID: "agt_projects", Provider: "pi", Cwd: agentCwd, WorkspaceID: workspace.WorkspaceID, LastStatus: "idle",
	}); err != nil {
		t.Fatal(err)
	}
	writeCorruptHomeJSON(t, env.home, filepath.Join("projects", "projects.json"))

	catalog, catalogErr := env.srv.queries().workspaceCatalog()
	if catalogErr == nil || !strings.Contains(catalogErr.Error(), "projects.json") || len(catalog.Workspaces) != 1 {
		t.Fatalf("workspaceCatalog partial result = projects %d workspaces %d err=%v", len(catalog.Projects), len(catalog.Workspaces), catalogErr)
	}
	agentData, agentErr := env.srv.queries().agentCatalog()
	if agentErr == nil || !strings.Contains(agentErr.Error(), "projects.json") || len(agentData.Agents) != 1 || len(agentData.Workspaces) != 1 {
		t.Fatalf("agentCatalog partial result = agents %d workspaces %d err=%v", len(agentData.Agents), len(agentData.Workspaces), agentErr)
	}
	inspected, inspectErr := env.srv.queries().workspaceInspect(workspace.WorkspaceID)
	if inspectErr == nil || !inspected.Found || inspected.Workspace.WorkspaceID != workspace.WorkspaceID {
		t.Fatalf("workspaceInspect partial result = %+v err=%v", inspected, inspectErr)
	}
	status, statusErr := env.srv.queries().agentStatus("agt_projects")
	if statusErr == nil || status.Agent == nil {
		t.Fatalf("agentStatus partial result = %+v err=%v", status, statusErr)
	}

	for _, request := range []map[string]any{
		{"type": "workspace.list.request", "requestId": "corrupt_project_ws_list"},
		{"type": "agent.list.request", "requestId": "corrupt_project_agent_list"},
		{"type": "project.list.request", "requestId": "corrupt_project_list"},
		{"type": "agent.get.request", "requestId": "corrupt_project_agent_get", "agentId": "agt_projects"},
	} {
		requestID := request["requestId"].(string)
		payload := env.wsRPCError(t, requestID, request)
		if message, _ := payload["error"].(string); !strings.Contains(message, "projects.json") {
			t.Fatalf("%s error = %q, want projects.json parse failure", requestID, message)
		}
	}

	requireMCPErrorMentions(t, env.mcpToolError(t, "list_workspaces", map[string]any{}), "projects.json")
	requireMCPErrorMentions(t, env.mcpToolError(t, "list_agents", map[string]any{}), "projects.json")
	requireMCPErrorMentions(t, env.mcpToolError(t, "inspect_workspace", map[string]any{
		"workspaceId": workspace.WorkspaceID,
	}), "projects.json")
	requireMCPErrorMentions(t, env.mcpToolError(t, "get_agent_status", map[string]any{
		"agentId": "agt_projects",
	}), "projects.json")
}

func TestTargetedAgentReadDistinguishesCorruptRecordFromMissingAgent(t *testing.T) {
	env := newQueryErrorTestEnv(t, t.TempDir())
	cwd := t.TempDir()
	if err := env.srv.Store().UpsertAgent(store.AgentRecord{
		ID: "agt_broken", Provider: "pi", Cwd: cwd, LastStatus: "idle",
	}); err != nil {
		t.Fatal(err)
	}
	agentPath := filepath.Join(env.home, "agents", store.ProjectDirNameFromCwd(cwd), "agt_broken.json")
	if err := os.WriteFile(agentPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Agent listings skip corrupt records by contract; the targeted read must surface the damage.
	listing := env.wsResponse(t, "agent_list_corrupt_skip", map[string]any{
		"type": "agent.list.request", "requestId": "agent_list_corrupt_skip",
	}, "agent.list.response")
	if entries, _ := listing["entries"].([]any); len(entries) != 0 {
		t.Fatalf("corrupt agent record leaked into listing: %+v", entries)
	}

	missing := env.wsResponse(t, "agent_get_missing", map[string]any{
		"type": "agent.get.request", "requestId": "agent_get_missing", "agentId": "agt_missing",
	}, "agent.get.response")
	if missing["agent"] != nil || missing["error"] != nil {
		t.Fatalf("missing agent response = %+v, want empty agent without error", missing)
	}
	corrupt := env.wsRPCError(t, "agent_get_corrupt", map[string]any{
		"type": "agent.get.request", "requestId": "agent_get_corrupt", "agentId": "agt_broken",
	})
	if message, _ := corrupt["error"].(string); !strings.Contains(message, "agt_broken.json") {
		t.Fatalf("corrupt agent error = %q, want targeted decode failure", message)
	}
}
