package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func readWSMessageUntil(t *testing.T, ctx context.Context, ws *websocket.Conn, wantType string, match func(map[string]any) bool) map[string]any {
	t.Helper()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s: %v", wantType, err)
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
		if envelope.Message.Type != wantType {
			continue
		}
		if match == nil || match(envelope.Message.Payload) {
			return envelope.Message.Payload
		}
	}
}

func findWorkspaceEntry(t *testing.T, payload map[string]any, workspaceID string) map[string]any {
	t.Helper()
	entries, _ := payload["entries"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if entry["id"] == workspaceID {
			return entry
		}
	}
	return nil
}

func findAgentEntry(t *testing.T, payload map[string]any, agentID string) map[string]any {
	t.Helper()
	entries, _ := payload["entries"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		agent, _ := entry["agent"].(map[string]any)
		if agent["id"] == agentID {
			return entry
		}
	}
	return nil
}

func TestWSAndMCPSurfacesShareWorkspaceCommandsAndQueries(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	_ = srv
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "parity-ws-workspace")
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.list.request", "requestId": "ws_subscribe",
		"subscribe": map[string]any{"subscriptionId": "parity-workspaces"},
	})
	readUntilSessionType(t, ctx, ws, "workspace.list.response", "")

	dir := t.TempDir()
	gitInit(t, dir)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.create.request", "requestId": "ws_create",
		"cwd": dir, "title": "WS Made",
	})
	createPayload := readUntilSessionType(t, ctx, ws, "workspace.create.response", "")
	if createPayload["error"] != nil {
		t.Fatalf("WS workspace create failed: %+v", createPayload)
	}
	workspace, _ := createPayload["workspace"].(map[string]any)
	workspaceID, _ := workspace["id"].(string)
	if workspaceID == "" {
		t.Fatalf("WS workspace create returned no id: %+v", createPayload)
	}

	listRes, listed := callMCPTool(t, session, "list_workspaces", map[string]any{"query": "WS Made"})
	if listRes.IsError || listed["totalCount"].(float64) != 1 {
		t.Fatalf("MCP list_workspaces did not see WS-created workspace: %+v %s", listed, mcpErrorText(listRes))
	}
	inspectRes, inspected := callMCPTool(t, session, "inspect_workspace", map[string]any{"workspaceId": workspaceID})
	if inspectRes.IsError || inspected["branch"] == nil || inspected["title"] != "WS Made" || inspected["workspaceId"] != workspaceID {
		t.Fatalf("MCP inspect_workspace = %+v %s", inspected, mcpErrorText(inspectRes))
	}

	branch := inspected["branch"]
	updateRes, updated := callMCPTool(t, session, "update_workspace", map[string]any{
		"workspaceId": workspaceID,
		"title":       "MCP Renamed",
		"metadata":    map[string]any{"notes": "shared command", "drop": true, "nested": map[string]any{"old": true}},
	})
	if updateRes.IsError || updated["title"] != "MCP Renamed" {
		t.Fatalf("MCP update_workspace = %+v %s", updated, mcpErrorText(updateRes))
	}
	updateEvent := readWSMessageUntil(t, ctx, ws, "workspace_update", func(payload map[string]any) bool {
		space, _ := payload["workspace"].(map[string]any)
		metadata, _ := space["metadata"].(map[string]any)
		return payload["kind"] == "upsert" && space["id"] == workspaceID && metadata["notes"] == "shared command"
	})
	projection := updateEvent["workspace"].(map[string]any)

	want := map[string]any{"notes": "shared command", "nested": map[string]any{"new": true}}
	for _, id := range []string{"patch", "retry"} {
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "workspace.metadata.patch.request", "requestId": id, "workspaceId": workspaceID,
			"patch": map[string]any{"drop": nil, "nested": map[string]any{"new": true}},
		})
		kind, reply := readSessionResponseForTestRequest(t, ctx, ws, id)
		if kind != "workspace.metadata.patch.response" || reply["workspaceId"] != workspaceID || reply["error"] != nil || !reflect.DeepEqual(reply["metadata"], want) {
			t.Fatalf("%s = %s %+v", id, kind, reply)
		}
	}
	res, inspected := callMCPTool(t, session, "inspect_workspace", map[string]any{"workspaceId": workspaceID})
	if res.IsError || inspected["title"] != "MCP Renamed" || inspected["branch"] != branch || !reflect.DeepEqual(inspected["metadata"], want) {
		t.Fatalf("inspect after patch = %+v %s", inspected, mcpErrorText(res))
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.list.request", "requestId": "ws_list_after_update",
	})
	_, listedPayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_list_after_update")
	wsList := listedPayload
	entry := findWorkspaceEntry(t, wsList, workspaceID)
	if entry == nil || entry["name"] != projection["name"] || !reflect.DeepEqual(entry["metadata"], want) {
		t.Fatalf("WS fetch_workspaces did not reflect MCP rename: %+v", entry)
	}

	archiveRes, archived := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": workspaceID})
	if archiveRes.IsError || archived["workspaceId"] != workspaceID {
		t.Fatalf("MCP archive_workspace = %+v %s", archived, mcpErrorText(archiveRes))
	}
	readWSMessageUntil(t, ctx, ws, "workspace_update", func(payload map[string]any) bool {
		return payload["kind"] == "remove" && payload["id"] == workspaceID
	})
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.list.request", "requestId": "ws_list_after_archive",
	})
	afterPayload := readUntilSessionType(t, ctx, ws, "workspace.list.response", "")
	if findWorkspaceEntry(t, afterPayload, workspaceID) != nil {
		t.Fatalf("WS fetch_workspaces still listed MCP-archived workspace: %+v", afterPayload)
	}
	_, afterListed := callMCPTool(t, session, "list_workspaces", map[string]any{"query": "MCP Renamed"})
	if afterListed["totalCount"].(float64) != 0 {
		t.Fatalf("MCP list_workspaces still listed archived workspace: %+v", afterListed)
	}

	missingMCP, _ := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": "wks_missing"})
	if !missingMCP.IsError || !strings.Contains(strings.ToLower(mcpErrorText(missingMCP)), "not found") {
		t.Fatalf("MCP archive missing workspace = %s", mcpErrorText(missingMCP))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.archive.request", "requestId": "ws_archive_missing", "workspaceId": "wks_missing",
	})
	wsMissingType, wsMissing := readSessionResponseForTestRequest(t, ctx, ws, "ws_archive_missing")
	if wsMissingType != "workspace.archive.response" || !strings.Contains(strings.ToLower(mcpStringField(wsMissing, "error")), "not found") {
		t.Fatalf("WS archive missing workspace = %s %+v", wsMissingType, wsMissing)
	}
}

func TestWSAndMCPSurfacesShareAgentCommandsAndQueries(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "parity-ws-agent")
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	dir := t.TempDir()
	wsRes, wsWorkspace := callMCPTool(t, session, "create_workspace", map[string]any{"isolation": "local", "path": dir})
	if wsRes.IsError {
		t.Fatalf("create workspace failed: %s", mcpErrorText(wsRes))
	}
	workspaceID, _ := wsWorkspace["workspaceId"].(string)

	createRes, created := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Parity Agent", "provider": "mock/ten-second-stream", "initialPrompt": "Say done",
		"workspaceId": workspaceID, "labels": map[string]any{"team": "parity"},
		"settings": map[string]any{"modeId": "approval-test"},
	})
	if createRes.IsError {
		t.Fatalf("MCP create_agent failed: %s", mcpErrorText(createRes))
	}
	agentID, _ := created["agentId"].(string)
	if agentID == "" {
		t.Fatalf("create_agent = %+v", created)
	}

	// Wait for the initial mock turn to settle so the WS and MCP snapshots compare a stable state.
	deadline := time.Now().Add(8 * time.Second)
	var status map[string]any
	for {
		_, status = callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": agentID})
		if status["status"] != "running" || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.get.request", "requestId": "ws_agent_status", "agentId": agentID,
	})
	wsStatusType, wsStatus := readSessionResponseForTestRequest(t, ctx, ws, "ws_agent_status")
	if wsStatusType != "agent.get.response" {
		t.Fatalf("WS agent.get.request = %s %+v", wsStatusType, wsStatus)
	}
	wsSnapshot, _ := wsStatus["agent"].(map[string]any)
	mcpSnapshot, _ := status["snapshot"].(map[string]any)
	if wsSnapshot["id"] != agentID || mcpSnapshot["id"] != agentID ||
		wsSnapshot["title"] != mcpSnapshot["title"] || wsSnapshot["status"] != mcpSnapshot["status"] ||
		wsSnapshot["currentModeId"] != mcpSnapshot["currentModeId"] {
		t.Fatalf("WS/MCP agent status diverged:\nws=%+v\nmcp=%+v", wsSnapshot, mcpSnapshot)
	}

	activityRes, activity := callMCPTool(t, session, "get_agent_activity", map[string]any{"agentId": agentID})
	if activityRes.IsError || activity["agentId"] != agentID || !strings.Contains(activity["content"].(string), "Say done") {
		t.Fatalf("MCP get_agent_activity = %+v %s", activity, mcpErrorText(activityRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.timeline.get.request", "requestId": "ws_timeline", "agentId": agentID,
	})
	_, timeline := readSessionResponseForTestRequest(t, ctx, ws, "ws_timeline")
	if timeline["agentId"] != agentID || timeline["error"] != nil {
		t.Fatalf("WS fetch_agent_timeline = %+v", timeline)
	}

	updateRes, updated := callMCPTool(t, session, "update_agent", map[string]any{
		"agentId": agentID, "name": "Renamed Parity", "labels": map[string]any{"team": "shared"},
	})
	if updateRes.IsError || updated["success"] != true {
		t.Fatalf("MCP update_agent = %+v %s", updated, mcpErrorText(updateRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.get.request", "requestId": "ws_agent_after_update", "agentId": agentID,
	})
	_, wsUpdated := readSessionResponseForTestRequest(t, ctx, ws, "ws_agent_after_update")
	wsUpdatedSnap, _ := wsUpdated["agent"].(map[string]any)
	wsUpdatedLabels, _ := wsUpdatedSnap["labels"].(map[string]any)
	if wsUpdatedSnap["title"] != "Renamed Parity" || wsUpdatedLabels["team"] != "shared" {
		t.Fatalf("WS agent.get.request did not reflect MCP update: %+v", wsUpdatedSnap)
	}

	modeRes, modeOut := callMCPTool(t, session, "set_agent_mode", map[string]any{"agentId": agentID, "modeId": "approval-test"})
	if modeRes.IsError || modeOut["success"] != true {
		t.Fatalf("MCP set_agent_mode = %+v %s", modeOut, mcpErrorText(modeRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.get.request", "requestId": "ws_agent_mode", "agentId": agentID,
	})
	_, wsMode := readSessionResponseForTestRequest(t, ctx, ws, "ws_agent_mode")
	modeSnap, _ := wsMode["agent"].(map[string]any)
	if modeSnap["currentModeId"] != "approval-test" {
		t.Fatalf("WS agent.get.request did not reflect MCP mode: %+v", modeSnap)
	}

	sendRes, sent := callMCPTool(t, session, "send_agent_prompt", map[string]any{"agentId": agentID, "prompt": "Second parity prompt"})
	if sendRes.IsError || sent["success"] != true {
		t.Fatalf("MCP send_agent_prompt = %+v %s", sent, mcpErrorText(sendRes))
	}

	// Archive through MCP; the WebSocket surface sees the notification and excludes the active row.
	archiveRes, archived := callMCPTool(t, session, "archive_agent", map[string]any{"agentId": agentID})
	if archiveRes.IsError || archived["success"] != true {
		t.Fatalf("MCP archive_agent = %+v %s", archived, mcpErrorText(archiveRes))
	}
	readWSMessageUntil(t, ctx, ws, "agent_archived", func(payload map[string]any) bool {
		return payload["agentId"] == agentID
	})
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.list.request", "requestId": "ws_agents_after_archive",
	})
	_, wsAgents := readSessionResponseForTestRequest(t, ctx, ws, "ws_agents_after_archive")
	if findAgentEntry(t, wsAgents, agentID) != nil {
		t.Fatalf("WS fetch_agents still listed MCP-archived agent: %+v", wsAgents)
	}
	_, archivedList := callMCPTool(t, session, "list_agents", map[string]any{"includeArchived": true, "query": "Renamed Parity"})
	if archivedList["totalCount"].(float64) != 1 {
		t.Fatalf("MCP list_agents includeArchived = %+v", archivedList)
	}

	// Kill through MCP; the WebSocket surface no longer finds the agent.
	secondRes, second := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Kill Parity", "provider": "mock/ten-second-stream", "initialPrompt": "Hi", "workspaceId": workspaceID,
	})
	if secondRes.IsError {
		t.Fatalf("create second agent failed: %s", mcpErrorText(secondRes))
	}
	secondID, _ := second["agentId"].(string)
	killRes, killed := callMCPTool(t, session, "kill_agent", map[string]any{"agentId": secondID})
	if killRes.IsError || killed["success"] != true {
		t.Fatalf("MCP kill_agent = %+v %s", killed, mcpErrorText(killRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.get.request", "requestId": "ws_killed_agent", "agentId": secondID,
	})
	_, killedPayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_killed_agent")
	if killedPayload["agent"] != nil {
		t.Fatalf("WS agent.get.request still returned killed agent: %+v", killedPayload)
	}
	if _, ok := srv.workspaceRecord(workspaceID); !ok {
		t.Fatal("workspace vanished while exercising agent commands")
	}

	// A missing agent fails on both surfaces without changing state.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.archive.request", "requestId": "ws_archive_missing", "agentId": "agt_missing",
	})
	missingType, missingPayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_archive_missing")
	if missingType != "rpc_error" || !strings.Contains(strings.ToLower(mcpStringField(missingPayload, "error")), "not found") {
		t.Fatalf("WS archive missing agent = %s %+v", missingType, missingPayload)
	}
	missingRes, _ := callMCPTool(t, session, "archive_agent", map[string]any{"agentId": "agt_missing"})
	if !missingRes.IsError {
		t.Fatalf("MCP archive missing agent must fail: %+v", missingRes)
	}
}

func TestWSAndMCPSurfacesShareTerminalScriptAndScheduleCommands(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	_ = srv
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "parity-ws-ops")
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	// Terminal: WS create, MCP list/capture/send/kill, WS observe removal.
	cwd := t.TempDir()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.create.request", "requestId": "ws_terminal_create", "cwd": cwd, "name": "Parity Shell",
	})
	terminalType, terminalPayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_terminal_create")
	if terminalType != "terminal.create.response" {
		t.Fatalf("WS create_terminal = %s %+v", terminalType, terminalPayload)
	}
	terminalEntry, _ := terminalPayload["terminal"].(map[string]any)
	terminalID, _ := terminalEntry["id"].(string)
	if terminalID == "" {
		t.Fatalf("WS terminal create = %+v", terminalPayload)
	}
	listRes, listed := callMCPTool(t, session, "list_terminals", map[string]any{"all": true})
	if listRes.IsError {
		t.Fatalf("MCP list_terminals failed: %s", mcpErrorText(listRes))
	}
	foundTerminal := false
	for _, raw := range listed["terminals"].([]any) {
		entry := raw.(map[string]any)
		if entry["id"] == terminalID {
			foundTerminal = true
		}
	}
	if !foundTerminal {
		t.Fatalf("MCP list_terminals did not see WS terminal: %+v", listed)
	}
	keysRes, keysOut := callMCPTool(t, session, "send_terminal_keys", map[string]any{
		"terminalId": terminalID, "keys": "echo parity\r", "literal": true,
	})
	if keysRes.IsError || keysOut["success"] != true {
		t.Fatalf("MCP send_terminal_keys = %+v %s", keysOut, mcpErrorText(keysRes))
	}
	deadline := time.Now().Add(8 * time.Second)
	captured := ""
	for time.Now().Before(deadline) {
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "terminal.capture.request", "requestId": "ws_capture", "terminalId": terminalID, "stripAnsi": true,
		})
		_, capturePayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_capture")
		lines, _ := capturePayload["lines"].([]any)
		parts := make([]string, 0, len(lines))
		for _, line := range lines {
			text, _ := line.(string)
			parts = append(parts, text)
		}
		captured = strings.Join(parts, "\n")
		if strings.Contains(captured, "parity") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !strings.Contains(captured, "parity") {
		t.Fatalf("WS capture_terminal did not observe MCP terminal input: %q", captured)
	}
	captureRes, capture := callMCPTool(t, session, "capture_terminal", map[string]any{"terminalId": terminalID, "scrollback": true})
	if captureRes.IsError || len(capture["lines"].([]any)) == 0 {
		t.Fatalf("MCP capture_terminal = %+v %s", capture, mcpErrorText(captureRes))
	}
	killRes, killed := callMCPTool(t, session, "kill_terminal", map[string]any{"terminalId": terminalID})
	if killRes.IsError || killed["success"] != true {
		t.Fatalf("MCP kill_terminal = %+v %s", killed, mcpErrorText(killRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.list.request", "requestId": "ws_terms_after_kill",
	})
	_, afterTerms := readSessionResponseForTestRequest(t, ctx, ws, "ws_terms_after_kill")
	for _, raw := range afterTerms["terminals"].([]any) {
		if raw.(map[string]any)["id"] == terminalID {
			t.Fatalf("WS list_terminals still listed killed terminal: %+v", afterTerms)
		}
	}

	// Workspace scripts: MCP start/stop/query and WS list observe the same state.
	scriptDir := t.TempDir()
	config := map[string]any{"scripts": map[string]any{"dev": "node -e 'setTimeout(function(){}, 30000)'"}}
	encoded, _ := json.Marshal(config)
	if err := os.WriteFile(filepath.Join(scriptDir, "byspace.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	wsCreateRes, wsCreated := callMCPTool(t, session, "create_workspace", map[string]any{"isolation": "local", "path": scriptDir})
	if wsCreateRes.IsError {
		t.Fatalf("create script workspace failed: %s", mcpErrorText(wsCreateRes))
	}
	scriptWorkspaceID := wsCreated["workspaceId"].(string)
	scriptListRes, scriptList := callMCPTool(t, session, "list_workspace_scripts", map[string]any{"workspaceId": scriptWorkspaceID})
	if scriptListRes.IsError || len(scriptList["scripts"].([]any)) != 1 {
		t.Fatalf("MCP list_workspace_scripts = %+v %s", scriptList, mcpErrorText(scriptListRes))
	}
	startRes, started := callMCPTool(t, session, "start_workspace_script", map[string]any{
		"workspaceId": scriptWorkspaceID, "scriptName": "dev",
	})
	if startRes.IsError || started["script"].(map[string]any)["lifecycle"] != "running" {
		t.Fatalf("MCP start_workspace_script = %+v %s", started, mcpErrorText(startRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.script.list.request", "requestId": "ws_script_list", "workspaceId": scriptWorkspaceID,
	})
	wsScriptType, wsScripts := readSessionResponseForTestRequest(t, ctx, ws, "ws_script_list")
	if wsScriptType != "workspace.script.list.response" {
		t.Fatalf("WS workspace.script.list = %s %+v", wsScriptType, wsScripts)
	}
	wsScriptsList, _ := wsScripts["scripts"].([]any)
	if len(wsScriptsList) != 1 || wsScriptsList[0].(map[string]any)["lifecycle"] != "running" {
		t.Fatalf("WS script list did not see MCP-started script: %+v", wsScripts)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.script.stop.request", "requestId": "ws_script_stop",
		"workspaceId": scriptWorkspaceID, "scriptName": "dev",
	})
	_, stopPayload := readSessionResponseForTestRequest(t, ctx, ws, "ws_script_stop")
	if script, _ := stopPayload["script"].(map[string]any); script["lifecycle"] != "stopped" {
		t.Fatalf("WS stop script = %+v", stopPayload)
	}
	_, afterScripts := callMCPTool(t, session, "list_workspace_scripts", map[string]any{"workspaceId": scriptWorkspaceID})
	if afterScripts["scripts"].([]any)[0].(map[string]any)["lifecycle"] != "stopped" {
		t.Fatalf("MCP script list did not see WS stop: %+v", afterScripts)
	}
	stopAgainRes, _ := callMCPTool(t, session, "stop_workspace_script", map[string]any{
		"workspaceId": scriptWorkspaceID, "scriptName": "dev",
	})
	if !stopAgainRes.IsError {
		t.Fatalf("stopping a stopped script through MCP must fail: %+v", stopAgainRes)
	}

	// Schedules: WS create/inspect/delete and MCP list/update/pause/resume share the store transition.
	scheduleCwd := t.TempDir()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.create.request", "requestId": "ws_schedule_create",
		"name": "WS Schedule", "prompt": "Run parity",
		"cadence": map[string]any{"type": "cron", "expression": "0 0 1 1 *"},
		"target": map[string]any{
			"type":   "new-agent",
			"config": map[string]any{"provider": "mock", "model": "e2e-fast-stream", "cwd": scheduleCwd},
		},
	})
	_, scheduleCreate := readSessionResponseForTestRequest(t, ctx, ws, "ws_schedule_create")
	createdSchedule, _ := scheduleCreate["schedule"].(map[string]any)
	scheduleID, _ := createdSchedule["id"].(string)
	if scheduleID == "" {
		t.Fatalf("WS schedule create = %+v", scheduleCreate)
	}
	scheduleListRes, scheduleList := callMCPTool(t, session, "list_schedules", map[string]any{})
	if scheduleListRes.IsError {
		t.Fatalf("MCP list_schedules failed: %s", mcpErrorText(scheduleListRes))
	}
	foundSchedule := false
	for _, raw := range scheduleList["schedules"].([]any) {
		if raw.(map[string]any)["id"] == scheduleID {
			foundSchedule = true
		}
	}
	if !foundSchedule {
		t.Fatalf("MCP list_schedules did not see WS-created schedule: %+v", scheduleList)
	}
	updateScheduleRes, updatedSchedule := callMCPTool(t, session, "update_schedule", map[string]any{
		"id": scheduleID, "name": "MCP Updated", "cron": "*/15 * * * *",
	})
	if updateScheduleRes.IsError || updatedSchedule["name"] != "MCP Updated" {
		t.Fatalf("MCP update_schedule = %+v %s", updatedSchedule, mcpErrorText(updateScheduleRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.inspect.request", "requestId": "ws_schedule_inspect", "scheduleId": scheduleID,
	})
	_, wsInspect := readSessionResponseForTestRequest(t, ctx, ws, "ws_schedule_inspect")
	wsSchedule, _ := wsInspect["schedule"].(map[string]any)
	if wsSchedule["name"] != "MCP Updated" || wsSchedule["cadence"].(map[string]any)["expression"] != "*/15 * * * *" {
		t.Fatalf("WS schedule inspect did not reflect MCP update: %+v", wsInspect)
	}
	pauseRes, paused := callMCPTool(t, session, "pause_schedule", map[string]any{"id": scheduleID})
	if pauseRes.IsError || paused["success"] != true {
		t.Fatalf("MCP pause_schedule = %+v %s", paused, mcpErrorText(pauseRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.inspect.request", "requestId": "ws_schedule_paused", "scheduleId": scheduleID,
	})
	_, wsPaused := readSessionResponseForTestRequest(t, ctx, ws, "ws_schedule_paused")
	if wsPaused["schedule"].(map[string]any)["status"] != "paused" {
		t.Fatalf("WS schedule inspect after MCP pause = %+v", wsPaused)
	}
	resumeRes, resumed := callMCPTool(t, session, "resume_schedule", map[string]any{"id": scheduleID})
	if resumeRes.IsError || resumed["success"] != true {
		t.Fatalf("MCP resume_schedule = %+v %s", resumed, mcpErrorText(resumeRes))
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.delete.request", "requestId": "ws_schedule_delete", "scheduleId": scheduleID,
	})
	_, deleted := readSessionResponseForTestRequest(t, ctx, ws, "ws_schedule_delete")
	if deleted["error"] != nil {
		t.Fatalf("WS schedule delete = %+v", deleted)
	}
	_, schedulesAfter := callMCPTool(t, session, "list_schedules", map[string]any{})
	if len(schedulesAfter["schedules"].([]any)) != 0 {
		t.Fatalf("MCP list_schedules still listed deleted schedule: %+v", schedulesAfter)
	}
	missingSchedule, _ := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": "missing"})
	if !missingSchedule.IsError {
		t.Fatalf("MCP inspect missing schedule must fail: %+v", missingSchedule)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.inspect.request", "requestId": "ws_schedule_missing", "scheduleId": "missing",
	})
	missingType, missingScheduleWS := readSessionResponseForTestRequest(t, ctx, ws, "ws_schedule_missing")
	if missingType != "rpc_error" || mcpStringField(missingScheduleWS, "error") == "" {
		t.Fatalf("WS inspect missing schedule = %s %+v", missingType, missingScheduleWS)
	}
}

func TestMCPToolsAndWSSessionsSharePermissionGate(t *testing.T) {
	srv, ts, token, allPerms := newMCPToolTestServer(t, t.TempDir())
	_ = token
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ownerWS := dialOpenSession(t, ctx, wsURL, "owner-permission-parity")
	restrictedWS := inviteRestrictedClient(t, ctx, ownerWS, wsURL, "read-only-parity", []string{"workspace.read", "daemon.read"})

	dir := t.TempDir()
	sendSessionFrame(t, ctx, ownerWS, map[string]any{
		"type": "workspace.create.request", "requestId": "owner_ws", "cwd": dir, "title": "Gate Workspace",
	})
	ownerCreated := readUntilSessionType(t, ctx, ownerWS, "workspace.create.response", "")
	if ownerCreated["error"] != nil {
		t.Fatalf("owner create workspace = %+v", ownerCreated)
	}
	workspaceID := ownerCreated["workspace"].(map[string]any)["id"].(string)

	_, readToken, err := srv.mcpServer.createToken("read parity", []string{"workspace.read", "daemon.read"}, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	readSession, closeRead := connectMCPToolClient(t, ts.URL+"/mcp", readToken)
	defer closeRead()

	// Both surfaces can read the same workspace.
	sendSessionFrame(t, ctx, restrictedWS, map[string]any{
		"type": "workspace.list.request", "requestId": "restricted_list",
	})
	restrictedList := readUntilSessionType(t, ctx, restrictedWS, "workspace.list.response", "")
	if findWorkspaceEntry(t, restrictedList, workspaceID) == nil {
		t.Fatalf("restricted WS could not read workspace: %+v", restrictedList)
	}
	mcpListRes, mcpList := callMCPTool(t, readSession, "list_workspaces", map[string]any{"query": "Gate Workspace"})
	if mcpListRes.IsError || mcpList["totalCount"].(float64) != 1 {
		t.Fatalf("restricted MCP could not read workspace: %+v %s", mcpList, mcpErrorText(mcpListRes))
	}

	// Both surfaces deny workspace creation and agent creation under the same permission ceiling.
	sendSessionFrame(t, ctx, restrictedWS, map[string]any{
		"type": "workspace.create.request", "requestId": "restricted_create", "cwd": t.TempDir(),
	})
	deniedType, deniedPayload := readSessionResponseForTestRequest(t, ctx, restrictedWS, "restricted_create")
	if deniedType != "status" || deniedPayload["status"] != "error" ||
		!strings.Contains(mcpStringField(deniedPayload, "error"), "Permission denied") {
		t.Fatalf("restricted WS workspace.create = %s %+v", deniedType, deniedPayload)
	}
	for _, toolName := range []string{"create_workspace", "create_agent", "archive_workspace", "update_agent"} {
		if mcpToolListed(t, readSession, toolName) {
			t.Fatalf("restricted MCP token listed write tool %s", toolName)
		}
	}
	for _, toolName := range []string{"list_workspaces", "inspect_workspace", "list_agents", "get_agent_status"} {
		if !mcpToolListed(t, readSession, toolName) {
			t.Fatalf("restricted MCP token missing read tool %s", toolName)
		}
	}
}

func mcpToolListed(t *testing.T, session *mcp.ClientSession, name string) bool {
	t.Helper()
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func TestMCPCancellationFailureAndReconnectStayOnSharedState(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	_ = srv
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	dir := t.TempDir()
	createRes, created := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "local", "path": dir, "title": "Cancel Workspace",
	})
	if createRes.IsError {
		t.Fatalf("create workspace failed: %s", mcpErrorText(createRes))
	}
	workspaceID := created["workspaceId"].(string)

	canceledCtx, cancelArchive := context.WithCancel(ctx)
	cancelArchive()
	if _, _, err := srv.mcpServer.mcpArchiveWorkspace(canceledCtx, map[string]any{"workspaceId": workspaceID}); err == nil {
		t.Fatal("canceled archive workspace must return an error")
	}
	if _, inspected := callMCPTool(t, session, "inspect_workspace", map[string]any{"workspaceId": workspaceID}); inspected["workspaceId"] != workspaceID {
		t.Fatalf("canceled archive changed workspace state: %+v", inspected)
	}

	// Retry succeeds after the canceled attempt.
	archiveRes, archived := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": workspaceID})
	if archiveRes.IsError || archived["workspaceId"] != workspaceID {
		t.Fatalf("retry archive workspace = %+v %s", archived, mcpErrorText(archiveRes))
	}

	// A WebSocket connection can disconnect and reconnect while MCP calls keep the shared state.
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	first := dialOpenSession(t, ctx, wsURL, "reconnect-one")
	sendSessionFrame(t, ctx, first, map[string]any{"type": "workspace.list.request", "requestId": "first_list"})
	if payload := readUntilSessionType(t, ctx, first, "workspace.list.response", ""); findWorkspaceEntry(t, payload, workspaceID) != nil {
		t.Fatalf("archived workspace leaked before reconnect: %+v", payload)
	}
	_ = first.Close(websocket.StatusNormalClosure, "test reconnect")

	second := dialOpenSession(t, ctx, wsURL, "reconnect-two")
	sendSessionFrame(t, ctx, second, map[string]any{"type": "workspace.list.request", "requestId": "second_list"})
	if payload := readUntilSessionType(t, ctx, second, "workspace.list.response", ""); findWorkspaceEntry(t, payload, workspaceID) != nil {
		t.Fatalf("archived workspace leaked after reconnect: %+v", payload)
	}
	// MCP tool calls continue to work after the WS churn and never register a capture sink.
	_, providers := callMCPTool(t, session, "list_providers", map[string]any{})
	if _, ok := providers["providers"].([]any); !ok {
		t.Fatalf("list_providers after reconnect = %+v", providers)
	}
}
