package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func mcpToolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func TestMCPAllToolsPreciseSchemasAndPermissionFiltering(t *testing.T) {
	srv, ts, token, allPerms := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 40 {
		t.Fatalf("tool count = %d, want 40", len(listed.Tools))
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}
	for name, tool := range tools {
		if tool.InputSchema == nil {
			t.Fatalf("%s missing input schema", name)
		}
		if tool.OutputSchema == nil {
			t.Fatalf("%s missing output schema", name)
		}
		encoded, _ := json.Marshal(tool.InputSchema)
		var input map[string]any
		if err := json.Unmarshal(encoded, &input); err != nil {
			t.Fatalf("%s input schema invalid JSON: %v", name, err)
		}
		if input["type"] != "object" || input["additionalProperties"] != false {
			t.Fatalf("%s input schema not precise: %s", name, encoded)
		}
		if string(encoded) == `{"additionalProperties":true,"type":"object"}` {
			t.Fatalf("%s still generic", name)
		}
		encodedOut, _ := json.Marshal(tool.OutputSchema)
		var output map[string]any
		if err := json.Unmarshal(encodedOut, &output); err != nil {
			t.Fatalf("%s output schema invalid JSON: %v", name, err)
		}
		if output["type"] != "object" || output["properties"] == nil {
			t.Fatalf("%s output schema not object: %s", name, encodedOut)
		}
	}
	// Spot-check the reference fields and enums on the remaining tools.
	inputProps := func(name string) map[string]any {
		encoded, _ := json.Marshal(tools[name].InputSchema)
		var schema map[string]any
		_ = json.Unmarshal(encoded, &schema)
		props, _ := schema["properties"].(map[string]any)
		return props
	}
	for _, field := range []string{"query", "workspaceId", "cwd", "statuses", "labels", "includeArchived", "includeBackground", "limit"} {
		if inputProps("list_agents")[field] == nil {
			t.Fatalf("list_agents missing %s", field)
		}
	}
	if inputProps("create_agent")["provider"] == nil || inputProps("create_agent")["settings"] == nil || inputProps("create_agent")["initialPrompt"] == nil {
		t.Fatalf("create_agent schema = %+v", inputProps("create_agent"))
	}
	if inputProps("send_agent_prompt")["activeTurnBehavior"] == nil {
		t.Fatalf("send_agent_prompt missing activeTurnBehavior")
	}
	if inputProps("update_agent")["settings"] == nil || inputProps("set_agent_mode")["modeId"] == nil {
		t.Fatalf("agent update schemas incomplete")
	}
	if inputProps("respond_to_permission")["response"] == nil {
		t.Fatalf("respond_to_permission missing response")
	}
	if inputProps("capture_terminal")["scrollback"] == nil || inputProps("capture_terminal")["stripAnsi"] == nil {
		t.Fatalf("capture_terminal schema incomplete: %+v", inputProps("capture_terminal"))
	}
	if inputProps("send_terminal_keys")["literal"] == nil {
		t.Fatalf("send_terminal_keys missing literal")
	}
	for _, field := range []string{"prompt", "cron", "timezone", "provider", "cwd", "isolation", "archiveOnFinish", "maxRuns", "expiresIn"} {
		if inputProps("create_schedule")[field] == nil {
			t.Fatalf("create_schedule missing %s", field)
		}
	}
	for _, field := range []string{"id", "cron", "timezone", "name", "prompt", "maxRuns", "provider", "model", "mode", "cwd", "archiveOnFinish", "expiresIn", "clearExpires"} {
		if inputProps("update_schedule")[field] == nil {
			t.Fatalf("update_schedule missing %s", field)
		}
	}

	// Permission filtering is exact per permission.
	cases := []struct {
		permission string
		want       []string
	}{
		{"daemon.read", []string{"inspect_provider", "list_hosts", "list_models", "list_profiles", "list_providers"}},
		{"workspace.read", []string{"capture_terminal", "get_agent_activity", "get_agent_status", "inspect_workspace", "list_agents", "list_pending_permissions", "list_terminals", "list_workspace_scripts", "list_workspaces"}},
		{"workspace.write", []string{"archive_agent", "cancel_agent", "create_agent", "create_terminal", "kill_agent", "kill_terminal", "respond_to_permission", "send_agent_prompt", "send_terminal_keys", "set_agent_mode", "start_workspace_script", "stop_workspace_script", "update_agent"}},
		{"workspace.manage", []string{"archive_workspace", "create_workspace", "rename_workspace", "update_workspace"}},
		{"automation.manage", []string{"create_schedule", "delete_schedule", "inspect_schedule", "list_schedules", "pause_schedule", "resume_schedule", "run_schedule_once", "schedule_logs", "update_schedule"}},
	}
	for _, tc := range cases {
		_, permToken, err := srv.mcpServer.createToken("perm-"+tc.permission, []string{tc.permission}, nil, allPerms)
		if err != nil {
			t.Fatal(err)
		}
		permSession, closePerm := connectMCPToolClient(t, ts.URL+"/mcp", permToken)
		got := mcpToolNames(t, permSession)
		closePerm()
		sort.Strings(tc.want)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("%s tools = %v, want %v", tc.permission, got, tc.want)
		}
	}
	// A read token cannot see write tools; a write token cannot see read tools.
	_, readOnlyToken, err := srv.mcpServer.createToken("read-only-check", []string{"workspace.read"}, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	readSession, closeRead := connectMCPToolClient(t, ts.URL+"/mcp", readOnlyToken)
	readNames := mcpToolNames(t, readSession)
	closeRead()
	if len(readNames) != 9 {
		t.Fatalf("workspace.read tools = %v", readNames)
	}
}

func TestMCPAgentToolsEndToEnd(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	srv, ts, token, _ := newMCPToolTestServer(t, home)
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	dir := t.TempDir()
	_, workspace := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "local", "path": dir, "title": "Agent Workspace",
	})
	workspaceID, _ := workspace["workspaceId"].(string)
	if workspaceID == "" {
		t.Fatalf("workspace = %+v", workspace)
	}

	createdRes, created := callMCPTool(t, session, "create_agent", map[string]any{
		"title":         "Agent Flow",
		"provider":      "mock/one-minute-stream",
		"initialPrompt": "Say done",
		"workspaceId":   workspaceID,
		"labels":        map[string]any{"team": "infra"},
		"settings": map[string]any{
			"modeId":   "approval-test",
			"features": map[string]any{"mockAssistantResponse": "Done from mock"},
		},
	})
	if createdRes.IsError {
		t.Fatalf("create_agent failed: %s", mcpErrorText(createdRes))
	}
	agentID, _ := created["agentId"].(string)
	if agentID == "" || created["type"] != "mock" || created["cwd"] == nil || created["workspaceId"] != workspaceID || created["currentModeId"] != "approval-test" {
		t.Fatalf("create_agent = %+v", created)
	}
	if modes, ok := created["availableModes"].([]any); !ok || len(modes) == 0 {
		t.Fatalf("create_agent modes = %+v", created["availableModes"])
	}
	if _, ok := created["guidance"].(string); !ok {
		t.Fatalf("create_agent guidance = %+v", created["guidance"])
	}
	// Invalid provider dialect returns a tool error.
	badCreate, _ := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Bad", "provider": "mock", "initialPrompt": "hi",
	})
	if !badCreate.IsError {
		t.Fatalf("provider without model must fail: %+v", badCreate)
	}

	// Wait for the initial mock turn to settle.
	var status map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, status = callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": agentID})
		if status["status"] != "running" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if status["status"] == nil {
		t.Fatalf("get_agent_status = %+v", status)
	}
	snapshot, _ := status["snapshot"].(map[string]any)
	if snapshot["id"] != agentID || snapshot["title"] != "Agent Flow" || snapshot["workspaceId"] != workspaceID {
		t.Fatalf("status snapshot = %+v", snapshot)
	}
	labels, _ := snapshot["labels"].(map[string]any)
	if labels["team"] != "infra" {
		t.Fatalf("snapshot labels = %+v", labels)
	}
	if _, ok := snapshot["availableModes"].([]any); !ok {
		t.Fatalf("snapshot availableModes = %+v", snapshot["availableModes"])
	}
	if _, ok := snapshot["pendingPermissions"].([]any); !ok {
		t.Fatalf("snapshot pendingPermissions = %+v", snapshot["pendingPermissions"])
	}

	// Short ID resolution works for status and activity.
	shortID := agentID[:8]
	_, statusShort := callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": shortID})
	if statusShort["status"] == nil {
		t.Fatalf("short status = %+v", statusShort)
	}
	activityRes, activity := callMCPTool(t, session, "get_agent_activity", map[string]any{"agentId": shortID})
	if activityRes.IsError {
		t.Fatalf("get_agent_activity failed: %s", mcpErrorText(activityRes))
	}
	if activity["agentId"] != agentID || activity["updateCount"].(float64) < 1 {
		t.Fatalf("activity = %+v", activity)
	}
	content, _ := activity["content"].(string)
	if !strings.Contains(content, "Showing all") || !strings.Contains(content, "Say done") || !strings.Contains(content, "Done from mock") {
		t.Fatalf("activity content = %q", content)
	}
	limitedRes, limited := callMCPTool(t, session, "get_agent_activity", map[string]any{"agentId": agentID, "limit": 1})
	if limitedRes.IsError || !strings.Contains(limited["content"].(string), "Showing 1 of") {
		t.Fatalf("limited activity = %+v %s", limited, mcpErrorText(limitedRes))
	}

	// list_agents compact list and filters.
	listRes, listed := callMCPTool(t, session, "list_agents", map[string]any{"query": "Agent Flow"})
	if listRes.IsError {
		t.Fatalf("list_agents failed: %s", mcpErrorText(listRes))
	}
	if listed["totalCount"].(float64) != 1 {
		t.Fatalf("list_agents = %+v", listed)
	}
	rows, _ := listed["agents"].([]any)
	row := rows[0].(map[string]any)
	if row["agentId"] != agentID || row["title"] != "Agent Flow" || row["provider"] != "mock/one-minute-stream" || row["workspaceId"] != workspaceID {
		t.Fatalf("list row = %+v", row)
	}
	if _, has := row["availableModes"]; has {
		t.Fatalf("list row leaked availableModes: %+v", row)
	}
	rowLabels, _ := row["labels"].(map[string]any)
	if rowLabels["team"] != "infra" {
		t.Fatalf("list labels = %+v", row)
	}
	_, filtered := callMCPTool(t, session, "list_agents", map[string]any{
		"workspaceId": workspaceID, "statuses": []any{"idle"}, "labels": map[string]any{"team": "infra"}, "limit": 1,
	})
	if filtered["totalCount"].(float64) != 1 {
		t.Fatalf("filtered list_agents = %+v", filtered)
	}
	_, none := callMCPTool(t, session, "list_agents", map[string]any{"labels": map[string]any{"team": "other"}})
	if none["totalCount"].(float64) != 0 {
		t.Fatalf("label filter = %+v", none)
	}

	// send_agent_prompt maps prompt, applies session mode, and reports status/disposition.
	sendRes, sent := callMCPTool(t, session, "send_agent_prompt", map[string]any{
		"agentId": agentID, "prompt": "Second prompt", "sessionMode": "approval-test",
	})
	if sendRes.IsError || sent["success"] != true || sent["status"] == nil {
		t.Fatalf("send_agent_prompt = %+v %s", sent, mcpErrorText(sendRes))
	}
	if sent["disposition"] != "turn_started" && sent["disposition"] != "steered" {
		t.Fatalf("send disposition = %+v", sent)
	}
	queuedRes, queued := callMCPTool(t, session, "send_agent_prompt", map[string]any{
		"agentId": agentID, "prompt": "Queued prompt", "activeTurnBehavior": "queue",
	})
	if !queuedRes.IsError || !strings.Contains(strings.ToLower(mcpErrorText(queuedRes)), "queue") {
		t.Fatalf("queue send must be rejected honestly = %+v %s", queued, mcpErrorText(queuedRes))
	}

	// update_agent updates metadata and runtime settings; no-op succeeds.
	updateRes, updated := callMCPTool(t, session, "update_agent", map[string]any{
		"agentId": agentID,
		"name":    "Renamed Agent",
		"labels":  map[string]any{"team": "platform"},
		"settings": map[string]any{
			"model":            "ten-second-stream",
			"modeId":           "load-test",
			"thinkingOptionId": "high",
			"features":         map[string]any{"mockAssistantResponse": "updated"},
		},
	})
	if updateRes.IsError || updated["success"] != true {
		t.Fatalf("update_agent = %+v %s", updated, mcpErrorText(updateRes))
	}
	record, err := srv.store.GetAgent(agentID)
	if err != nil || record == nil {
		t.Fatalf("record = %+v err=%v", record, err)
	}
	if record.Title == nil || *record.Title != "Renamed Agent" || record.Labels["team"] != "platform" {
		t.Fatalf("updated record = %+v", record)
	}
	if record.Config == nil || record.Config.Model == nil || *record.Config.Model != "ten-second-stream" ||
		record.Config.ThinkingOptionID == nil || *record.Config.ThinkingOptionID != "high" ||
		record.Config.ModeID == nil || *record.Config.ModeID != "load-test" ||
		record.Config.FeatureValues["mockAssistantResponse"] != "updated" {
		t.Fatalf("updated config = %+v", record.Config)
	}
	noopRes, noop := callMCPTool(t, session, "update_agent", map[string]any{"agentId": agentID})
	if noopRes.IsError || noop["success"] != true {
		t.Fatalf("update_agent no-op = %+v %s", noop, mcpErrorText(noopRes))
	}
	// Clearing model and thinking works.
	clearRes, _ := callMCPTool(t, session, "update_agent", map[string]any{
		"agentId":  agentID,
		"settings": map[string]any{"model": nil, "thinkingOptionId": nil},
	})
	if clearRes.IsError {
		t.Fatalf("update_agent clear failed: %s", mcpErrorText(clearRes))
	}
	record, _ = srv.store.GetAgent(agentID)
	if record.Config == nil || record.Config.Model != nil || record.Config.ThinkingOptionID != nil {
		t.Fatalf("clear model/thinking = %+v", record.Config)
	}

	// set_agent_mode.
	modeRes, mode := callMCPTool(t, session, "set_agent_mode", map[string]any{"agentId": agentID, "modeId": "approval-test"})
	if modeRes.IsError || mode["success"] != true || mode["newMode"] != "approval-test" {
		t.Fatalf("set_agent_mode = %+v %s", mode, mcpErrorText(modeRes))
	}

	// respond_to_permission rejects unknown pending requests with a tool error.
	permRes, _ := callMCPTool(t, session, "respond_to_permission", map[string]any{
		"agentId": agentID, "requestId": "missing-permission", "response": map[string]any{"behavior": "allow"},
	})
	if !permRes.IsError {
		t.Fatalf("respond_to_permission missing = %+v", permRes)
	}

	// cancel_agent on an idle agent reports success false.
	cancelRes, cancelled := callMCPTool(t, session, "cancel_agent", map[string]any{"agentId": agentID})
	if cancelRes.IsError || cancelled["success"] != false {
		t.Fatalf("cancel idle = %+v %s", cancelled, mcpErrorText(cancelRes))
	}

	// archive_agent archives; includeArchived reveals it.
	archiveRes, archived := callMCPTool(t, session, "archive_agent", map[string]any{"agentId": agentID})
	if archiveRes.IsError || archived["success"] != true {
		t.Fatalf("archive_agent = %+v %s", archived, mcpErrorText(archiveRes))
	}
	_, hidden := callMCPTool(t, session, "list_agents", map[string]any{"query": "Renamed Agent"})
	if hidden["totalCount"].(float64) != 0 {
		t.Fatalf("archived agent listed by default: %+v", hidden)
	}
	_, visibleArchived := callMCPTool(t, session, "list_agents", map[string]any{"includeArchived": true, "query": "Renamed Agent"})
	if visibleArchived["totalCount"].(float64) != 1 {
		t.Fatalf("includeArchived = %+v", visibleArchived)
	}
	archivedRow := visibleArchived["agents"].([]any)[0].(map[string]any)
	if archivedRow["archivedAt"] == nil {
		t.Fatalf("archived row missing archivedAt: %+v", archivedRow)
	}
	// Archived agent status remains readable.
	archivedStatus, _ := callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": agentID})
	if archivedStatus.IsError {
		t.Fatalf("archived get_agent_status failed: %s", mcpErrorText(archivedStatus))
	}

	// kill_agent deletes permanently.
	secondRes, second := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Kill Flow", "provider": "mock/ten-second-stream", "initialPrompt": "Hi", "workspaceId": workspaceID,
	})
	if secondRes.IsError {
		t.Fatalf("second create failed: %s", mcpErrorText(secondRes))
	}
	secondID := second["agentId"].(string)
	killRes, killed := callMCPTool(t, session, "kill_agent", map[string]any{"agentId": secondID})
	if killRes.IsError || killed["success"] != true {
		t.Fatalf("kill_agent = %+v %s", killed, mcpErrorText(killRes))
	}
	_, afterKill := callMCPTool(t, session, "list_agents", map[string]any{"includeArchived": true, "query": "Kill Flow"})
	if afterKill["totalCount"].(float64) != 0 {
		t.Fatalf("killed agent still listed: %+v", afterKill)
	}

	// background agents are hidden unless includeBackground is set.
	bgRes, bgCreated := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Background Flow", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
		"workspaceId": workspaceID, "background": true,
		"settings": map[string]any{"features": map[string]any{"mockAssistantResponse": "bg"}},
	})
	if bgRes.IsError {
		t.Fatalf("background create failed: %s", mcpErrorText(bgRes))
	}
	bgID := bgCreated["agentId"].(string)
	_, defaultList := callMCPTool(t, session, "list_agents", map[string]any{"query": "Background Flow"})
	if defaultList["totalCount"].(float64) != 0 {
		t.Fatalf("background agent leaked: %+v", defaultList)
	}
	_, withBackground := callMCPTool(t, session, "list_agents", map[string]any{"query": "Background Flow", "includeBackground": true})
	if withBackground["totalCount"].(float64) != 1 || withBackground["agents"].([]any)[0].(map[string]any)["background"] != true {
		t.Fatalf("includeBackground = %+v", withBackground)
	}
	_, bgStatus := callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": bgID})
	if bgStatus["snapshot"].(map[string]any)["background"] != true {
		t.Fatalf("background snapshot = %+v", bgStatus)
	}
	_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": bgID})

	// respond_to_permission resolves a real pending permission request.
	permAgentRes, permAgent := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Permission Flow", "provider": "mock/ten-second-stream", "initialPrompt": "emit synthetic plan approval", "workspaceId": workspaceID,
	})
	if permAgentRes.IsError {
		t.Fatalf("permission agent create failed: %s", mcpErrorText(permAgentRes))
	}
	permAgentID := permAgent["agentId"].(string)
	var pendingRequestID string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		_, pending := callMCPTool(t, session, "list_pending_permissions", map[string]any{})
		for _, raw := range pending["permissions"].([]any) {
			entry := raw.(map[string]any)
			if entry["agentId"] == permAgentID {
				pendingRequestID = entry["request"].(map[string]any)["id"].(string)
			}
		}
		if pendingRequestID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pendingRequestID == "" {
		t.Fatal("no pending permission for plan approval prompt")
	}
	respondRes, responded := callMCPTool(t, session, "respond_to_permission", map[string]any{
		"agentId": permAgentID, "requestId": pendingRequestID, "response": map[string]any{"behavior": "allow"},
	})
	if respondRes.IsError || responded["success"] != true {
		t.Fatalf("respond_to_permission = %+v %s", responded, mcpErrorText(respondRes))
	}
	_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": permAgentID})

	// cancel_agent on a running agent succeeds.
	runRes, running := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Run Flow", "provider": "mock/five-minute-stream", "initialPrompt": "Keep going", "workspaceId": workspaceID,
	})
	if runRes.IsError {
		t.Fatalf("running create failed: %s", mcpErrorText(runRes))
	}
	runID := running["agentId"].(string)
	activeQueueRes, _ := callMCPTool(t, session, "send_agent_prompt", map[string]any{
		"agentId": runID, "prompt": "Queue during active turn", "activeTurnBehavior": "queue",
	})
	if !activeQueueRes.IsError || !strings.Contains(strings.ToLower(mcpErrorText(activeQueueRes)), "queue") {
		t.Fatalf("queue during active turn = %+v %s", activeQueueRes, mcpErrorText(activeQueueRes))
	}
	_, stillRunning := callMCPTool(t, session, "get_agent_status", map[string]any{"agentId": runID})
	if stillRunning["status"] != "running" {
		t.Fatalf("queue request interrupted the active turn: %+v", stillRunning)
	}
	cancelRunRes, cancelRun := callMCPTool(t, session, "cancel_agent", map[string]any{"agentId": runID})
	if cancelRunRes.IsError || cancelRun["success"] != true {
		t.Fatalf("cancel running = %+v %s", cancelRun, mcpErrorText(cancelRunRes))
	}
	_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": runID})
}

func TestMCPTerminalToolsEndToEnd(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	_ = srv
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	cwd := t.TempDir()
	createRes, created := callMCPTool(t, session, "create_terminal", map[string]any{"cwd": cwd, "name": "MCP Shell"})
	if createRes.IsError {
		t.Fatalf("create_terminal failed: %s", mcpErrorText(createRes))
	}
	terminalID, _ := created["id"].(string)
	if terminalID == "" || created["name"] != "MCP Shell" || created["cwd"] != cwd {
		t.Fatalf("create_terminal = %+v", created)
	}
	listRes, listed := callMCPTool(t, session, "list_terminals", map[string]any{"cwd": cwd})
	if listRes.IsError {
		t.Fatalf("list_terminals failed: %s", mcpErrorText(listRes))
	}
	terminals := listed["terminals"].([]any)
	if len(terminals) != 1 {
		t.Fatalf("list_terminals = %+v", listed)
	}
	entry := terminals[0].(map[string]any)
	if entry["id"] != terminalID || entry["name"] != "MCP Shell" || entry["cwd"] != cwd {
		t.Fatalf("terminal entry = %+v", entry)
	}
	if _, has := entry["activity"]; has {
		t.Fatalf("terminal list leaked activity: %+v", entry)
	}
	_, allList := callMCPTool(t, session, "list_terminals", map[string]any{"all": true})
	if len(allList["terminals"].([]any)) != 1 {
		t.Fatalf("list_terminals all = %+v", allList)
	}
	missingKill, _ := callMCPTool(t, session, "kill_terminal", map[string]any{"terminalId": "missing"})
	if !missingKill.IsError || !strings.Contains(strings.ToLower(mcpErrorText(missingKill)), "not found") {
		t.Fatalf("missing kill = %+v %s", missingKill, mcpErrorText(missingKill))
	}
	// send_terminal_keys literal text and capture output.
	keysRes, keysOut := callMCPTool(t, session, "send_terminal_keys", map[string]any{
		"terminalId": terminalID, "keys": "echo mcp_hello\r", "literal": true,
	})
	if keysRes.IsError || keysOut["success"] != true {
		t.Fatalf("send_terminal_keys = %+v %s", keysOut, mcpErrorText(keysRes))
	}
	capturedText := ""
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		captureRes, capture := callMCPTool(t, session, "capture_terminal", map[string]any{
			"terminalId": terminalID, "scrollback": true,
		})
		if captureRes.IsError {
			t.Fatalf("capture_terminal failed: %s", mcpErrorText(captureRes))
		}
		lines := capture["lines"].([]any)
		parts := make([]string, 0, len(lines))
		for _, line := range lines {
			parts = append(parts, line.(string))
		}
		capturedText = strings.Join(parts, "\n")
		if strings.Contains(capturedText, "mcp_hello") {
			if capture["terminalId"] != terminalID || capture["totalLines"] == nil {
				t.Fatalf("capture payload = %+v", capture)
			}
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(capturedText, "mcp_hello") {
		t.Fatalf("capture never contained command output: %q", capturedText)
	}
	// Key tokens are resolved before sending.
	tokenRes, tokenOut := callMCPTool(t, session, "send_terminal_keys", map[string]any{
		"terminalId": terminalID, "keys": "C-l",
	})
	if tokenRes.IsError || tokenOut["success"] != true {
		t.Fatalf("send_terminal_keys token = %+v %s", tokenOut, mcpErrorText(tokenRes))
	}
	// Missing terminals error.
	missingCapture, _ := callMCPTool(t, session, "capture_terminal", map[string]any{"terminalId": "missing"})
	if !missingCapture.IsError || !strings.Contains(strings.ToLower(mcpErrorText(missingCapture)), "not found") {
		t.Fatalf("missing capture = %+v %s", missingCapture, mcpErrorText(missingCapture))
	}
	missingKeys, _ := callMCPTool(t, session, "send_terminal_keys", map[string]any{"terminalId": "missing", "keys": "Enter"})
	if !missingKeys.IsError || !strings.Contains(strings.ToLower(mcpErrorText(missingKeys)), "not found") {
		t.Fatalf("missing send keys = %+v %s", missingKeys, mcpErrorText(missingKeys))
	}
	killRes, killed := callMCPTool(t, session, "kill_terminal", map[string]any{"terminalId": terminalID})
	if killRes.IsError || killed["success"] != true {
		t.Fatalf("kill_terminal = %+v %s", killed, mcpErrorText(killRes))
	}
	_, after := callMCPTool(t, session, "list_terminals", map[string]any{"all": true})
	if len(after["terminals"].([]any)) != 0 {
		t.Fatalf("terminal still listed after kill: %+v", after)
	}
}

func TestMCPScheduleToolsEndToEnd(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	_, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	cwd := t.TempDir()
	createRes, created := callMCPTool(t, session, "create_schedule", map[string]any{
		"prompt":          "Run check",
		"cron":            "0 0 1 1 *",
		"timezone":        "America/New_York",
		"name":            "Daily check",
		"provider":        "mock/e2e-fast-stream",
		"cwd":             cwd,
		"maxRuns":         5,
		"archiveOnFinish": false,
		"expiresIn":       "1h",
	})
	if createRes.IsError {
		t.Fatalf("create_schedule failed: %s", mcpErrorText(createRes))
	}
	scheduleID, _ := created["id"].(string)
	if scheduleID == "" || created["name"] != "Daily check" || created["status"] != "active" || created["maxRuns"].(float64) != 5 {
		t.Fatalf("create_schedule = %+v", created)
	}
	cadence := created["cadence"].(map[string]any)
	if cadence["type"] != "cron" || cadence["expression"] != "0 0 1 1 *" || cadence["timezone"] != "America/New_York" {
		t.Fatalf("cadence = %+v", cadence)
	}
	target := created["target"].(map[string]any)
	config := target["config"].(map[string]any)
	if target["type"] != "new-agent" || config["provider"] != "mock" || config["model"] != "e2e-fast-stream" || config["cwd"] != cwd || config["archiveOnFinish"] != false {
		t.Fatalf("target = %+v", target)
	}
	if created["expiresAt"] == nil {
		t.Fatalf("expiresAt missing: %+v", created)
	}
	// Provider alone works; provider/model with slash is split.
	_, providerOnly := callMCPTool(t, session, "create_schedule", map[string]any{
		"prompt": "Second", "cron": "0 0 1 1 *", "provider": "mock", "cwd": cwd,
	})
	providerOnlyID := providerOnly["id"].(string)
	providerOnlyConfig := providerOnly["target"].(map[string]any)["config"].(map[string]any)
	if providerOnlyConfig["provider"] != "mock" || providerOnlyConfig["model"] != nil {
		t.Fatalf("provider only target = %+v", providerOnly)
	}
	// Missing provider / missing cron / invalid timezone / invalid expiry fail.
	for _, args := range []map[string]any{
		{"prompt": "p", "cron": "*/5 * * * *"},
		{"prompt": "p", "provider": "mock"},
		{"prompt": "p", "cron": "*/5 * * * *", "provider": "mock", "timezone": "   "},
		{"prompt": "p", "cron": "*/5 * * * *", "provider": "mock", "expiresIn": "forever"},
	} {
		res, _ := callMCPTool(t, session, "create_schedule", args)
		if !res.IsError {
			t.Fatalf("create_schedule %+v must fail", args)
		}
	}

	listRes, listed := callMCPTool(t, session, "list_schedules", map[string]any{})
	if listRes.IsError {
		t.Fatalf("list_schedules failed: %s", mcpErrorText(listRes))
	}
	if len(listed["schedules"].([]any)) != 2 {
		t.Fatalf("list_schedules = %+v", listed)
	}
	inspectRes, inspected := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": scheduleID})
	if inspectRes.IsError || inspected["id"] != scheduleID || inspected["prompt"] != "Run check" {
		t.Fatalf("inspect_schedule = %+v %s", inspected, mcpErrorText(inspectRes))
	}
	if runs, ok := inspected["runs"].([]any); !ok || len(runs) != 0 {
		t.Fatalf("inspect runs = %+v", inspected["runs"])
	}

	// update_schedule transforms cadence, provider/model/mode/cwd/expiry and clears fields.
	updateRes, updated := callMCPTool(t, session, "update_schedule", map[string]any{
		"id":              scheduleID,
		"name":            "Updated check",
		"prompt":          "Updated prompt",
		"cron":            "*/15 * * * *",
		"timezone":        "Europe/Zurich",
		"provider":        "mock/ten-second-stream",
		"mode":            "approval-test",
		"cwd":             cwd,
		"archiveOnFinish": true,
		"maxRuns":         nil,
		"expiresIn":       "2h",
	})
	if updateRes.IsError {
		t.Fatalf("update_schedule failed: %s", mcpErrorText(updateRes))
	}
	if updated["name"] != "Updated check" || updated["prompt"] != "Updated prompt" || updated["maxRuns"] != nil || updated["expiresAt"] == nil {
		t.Fatalf("updated schedule = %+v", updated)
	}
	updatedCadence := updated["cadence"].(map[string]any)
	if updatedCadence["expression"] != "*/15 * * * *" || updatedCadence["timezone"] != "Europe/Zurich" {
		t.Fatalf("updated cadence = %+v", updatedCadence)
	}
	updatedConfig := updated["target"].(map[string]any)["config"].(map[string]any)
	if updatedConfig["provider"] != "mock" || updatedConfig["model"] != "ten-second-stream" || updatedConfig["modeId"] != "approval-test" || updatedConfig["archiveOnFinish"] != true {
		t.Fatalf("updated target = %+v", updatedConfig)
	}
	clearRes, cleared := callMCPTool(t, session, "update_schedule", map[string]any{
		"id": scheduleID, "model": nil, "mode": nil, "clearExpires": true,
	})
	if clearRes.IsError || cleared["expiresAt"] != nil {
		t.Fatalf("clear schedule = %+v %s", cleared, mcpErrorText(clearRes))
	}
	clearConfig := cleared["target"].(map[string]any)["config"].(map[string]any)
	if _, hasModel := clearConfig["model"]; hasModel {
		t.Fatalf("model not cleared: %+v", clearConfig)
	}
	if _, hasMode := clearConfig["modeId"]; hasMode {
		t.Fatalf("mode not cleared: %+v", clearConfig)
	}
	// Hidden every input converts to cron.
	everyRes, everyOut := callMCPTool(t, session, "update_schedule", map[string]any{"id": scheduleID, "every": "10m"})
	if everyRes.IsError || everyOut["cadence"].(map[string]any)["expression"] != "*/10 * * * *" {
		t.Fatalf("every update = %+v %s", everyOut, mcpErrorText(everyRes))
	}
	// Restore the fast mock model before running once.
	modelRes, _ := callMCPTool(t, session, "update_schedule", map[string]any{"id": scheduleID, "model": "e2e-fast-stream"})
	if modelRes.IsError {
		t.Fatalf("restore model failed: %s", mcpErrorText(modelRes))
	}
	// Conflicting / invalid update inputs fail.
	for _, args := range []map[string]any{
		{"id": scheduleID, "timezone": "UTC"},
		{"id": scheduleID, "provider": "mock/one", "model": "two"},
		{"id": scheduleID, "expiresIn": "1h", "clearExpires": true},
		{"id": scheduleID, "cron": "* * * * *", "every": "5m"},
		{"id": scheduleID, "timezone": "   ", "cron": "* * * * *"},
	} {
		res, _ := callMCPTool(t, session, "update_schedule", args)
		if !res.IsError {
			t.Fatalf("update_schedule %+v must fail", args)
		}
	}
	// Park the cadence far in the future so a wall-clock boundary cannot start
	// an automatic run while the test exercises pause, resume, and run-once.
	parkRes, parked := callMCPTool(t, session, "update_schedule", map[string]any{
		"id": scheduleID, "cron": "0 0 1 1 *",
	})
	if parkRes.IsError || parked["cadence"].(map[string]any)["expression"] != "0 0 1 1 *" {
		t.Fatalf("park schedule = %+v %s", parked, mcpErrorText(parkRes))
	}

	// pause/resume.
	pauseRes, paused := callMCPTool(t, session, "pause_schedule", map[string]any{"id": scheduleID})
	if pauseRes.IsError || paused["success"] != true {
		t.Fatalf("pause_schedule = %+v %s", paused, mcpErrorText(pauseRes))
	}
	_, pausedState := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": scheduleID})
	if pausedState["status"] != "paused" {
		t.Fatalf("paused state = %+v", pausedState)
	}
	resumeRes, resumed := callMCPTool(t, session, "resume_schedule", map[string]any{"id": scheduleID})
	if resumeRes.IsError || resumed["success"] != true {
		t.Fatalf("resume_schedule = %+v %s", resumed, mcpErrorText(resumeRes))
	}
	_, resumedState := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": scheduleID})
	if resumedState["status"] != "active" {
		t.Fatalf("resumed state = %+v", resumedState)
	}

	// run-once runs the schedule and logs returns the run.
	runRes, ran := callMCPTool(t, session, "run_schedule_once", map[string]any{"id": scheduleID})
	if runRes.IsError {
		t.Fatalf("run_schedule_once failed: %s", mcpErrorText(runRes))
	}
	runs := ran["runs"].([]any)
	if len(runs) != 1 {
		t.Fatalf("ran schedule = %+v", ran)
	}
	run := runs[0].(map[string]any)
	if run["status"] != "succeeded" || run["agentId"] == nil || run["output"] == nil {
		t.Fatalf("schedule run = %+v", run)
	}
	logsRes, logs := callMCPTool(t, session, "schedule_logs", map[string]any{"id": scheduleID})
	if logsRes.IsError || len(logs["runs"].([]any)) != 1 {
		t.Fatalf("schedule_logs = %+v %s", logs, mcpErrorText(logsRes))
	}
	deleteRes, deleted := callMCPTool(t, session, "delete_schedule", map[string]any{"id": scheduleID})
	if deleteRes.IsError || deleted["success"] != true {
		t.Fatalf("delete_schedule = %+v %s", deleted, mcpErrorText(deleteRes))
	}
	_, after := callMCPTool(t, session, "list_schedules", map[string]any{})
	if len(after["schedules"].([]any)) != 1 {
		t.Fatalf("schedule still listed after delete: %+v", after)
	}
	deleteRes2, _ := callMCPTool(t, session, "delete_schedule", map[string]any{"id": providerOnlyID})
	if deleteRes2.IsError {
		t.Fatalf("delete second schedule: %s", mcpErrorText(deleteRes2))
	}
	// Unknown schedule returns a tool error.
	missingRes, _ := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": "missing"})
	if !missingRes.IsError {
		t.Fatalf("inspect missing must error: %+v", missingRes)
	}
}

func TestMCPToolErrorsFromAsyncAndStatusMessages(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	// Invalid create_agent payload error surfaces.
	badRes, _ := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Bad", "provider": "unknown/x", "initialPrompt": "hi", "workspaceId": "missing-workspace",
	})
	if !badRes.IsError || !strings.Contains(mcpErrorText(badRes), "unknown workspace") {
		t.Fatalf("bad create = %+v %s", badRes, mcpErrorText(badRes))
	}
	_ = srv
	// archive_workspace uses async handler and still returns structured result.
	dir := t.TempDir()
	_, ws := callMCPTool(t, session, "create_workspace", map[string]any{"isolation": "local", "path": dir, "title": "Async"})
	wsID := ws["workspaceId"].(string)
	archiveRes, archived := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": wsID})
	if archiveRes.IsError || archived["workspaceId"] != wsID {
		t.Fatalf("archive workspace = %+v %s", archived, mcpErrorText(archiveRes))
	}
	// Missing workspace script error surfaces payload error.
	startRes, _ := callMCPTool(t, session, "start_workspace_script", map[string]any{"workspaceId": wsID, "scriptName": "dev"})
	if !startRes.IsError {
		t.Fatalf("start script archived workspace must error: %+v", startRes)
	}
	// Token with all permissions includes every tool after filtering.
	_, allToken, err := srv.mcpServer.createToken("all", authz.OwnerPermissions(), nil, authz.OwnerPermissions())
	if err != nil {
		t.Fatal(err)
	}
	allSession, closeAll := connectMCPToolClient(t, ts.URL+"/mcp", allToken)
	defer closeAll()
	names := mcpToolNames(t, allSession)
	if len(names) != 40 {
		t.Fatalf("all tools = %d: %v", len(names), names)
	}
}

func TestMCPCreateAgentHonorsDetachedSubscribeAndOmittedWorkspace(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	createdRes, created := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Default Workspace Agent", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
	})
	if createdRes.IsError {
		t.Fatalf("create_agent without workspaceId failed: %s", mcpErrorText(createdRes))
	}
	workspaceID, _ := created["workspaceId"].(string)
	if workspaceID == "" {
		t.Fatalf("create_agent without workspaceId did not create/select a workspace: %+v", created)
	}
	ws, ok := srv.workspaceRecord(workspaceID)
	if !ok || ws.IsBySpaceOwnedDirectory != true {
		t.Fatalf("created local workspace = %+v", ws)
	}
	if created["detached"] != false {
		t.Fatalf("default detached = %+v, want false", created["detached"])
	}
	agentID, _ := created["agentId"].(string)
	_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": agentID})

	detachedRes, _ := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Detached Outside Scope", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
		"workspaceId": workspaceID, "detached": true,
	})
	if !detachedRes.IsError || !strings.Contains(mcpErrorText(detachedRes), "agent-scoped") {
		t.Fatalf("detached outside agent scope = %+v %s", detachedRes, mcpErrorText(detachedRes))
	}
	subscribeRes, _ := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Subscribe Unsupported", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
		"workspaceId": workspaceID, "subscribe": true,
	})
	if !subscribeRes.IsError || !strings.Contains(strings.ToLower(mcpErrorText(subscribeRes)), "not supported") {
		t.Fatalf("subscribe=true = %+v %s", subscribeRes, mcpErrorText(subscribeRes))
	}
}

func TestMCPAgentScopeDefaultsAndRemoteServerIDHonesty(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ts, token, allPerms := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	dir := t.TempDir()
	_, workspace := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "local", "path": dir, "title": "Scoped Workspace",
	})
	workspaceID := workspace["workspaceId"].(string)
	createdRes, created := callMCPTool(t, session, "create_agent", map[string]any{
		"title": "Scoped Caller", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
		"workspaceId": workspaceID,
	})
	if createdRes.IsError {
		t.Fatalf("create_agent failed: %s", mcpErrorText(createdRes))
	}
	agentID := created["agentId"].(string)

	ctx := withMCPCallerAgentID(context.Background(), agentID)
	runtime := srv.mcpServer
	inspected, err := runtime.mcpInspectWorkspace(ctx, map[string]any{})
	if err != nil || inspected["workspaceId"] != workspaceID {
		t.Fatalf("agent-scoped inspect_workspace = %+v %v", inspected, err)
	}
	renamed, err := runtime.mcpRenameWorkspace(ctx, map[string]any{"title": "Scoped Renamed"})
	if err != nil || renamed["workspaceId"] != workspaceID || renamed["title"] != "Scoped Renamed" {
		t.Fatalf("agent-scoped rename_workspace = %+v %v", renamed, err)
	}
	updated, err := runtime.mcpUpdateWorkspace(ctx, map[string]any{
		"metadata": map[string]any{"owner": "agent"},
	})
	if err != nil || updated["workspaceId"] != workspaceID {
		t.Fatalf("agent-scoped update_workspace = %+v %v", updated, err)
	}
	if _, err := runtime.mcpInspectProvider(ctx, map[string]any{"provider": "mock"}); err != nil {
		t.Fatalf("agent-scoped inspect_provider without cwd failed: %v", err)
	}
	terminal, err := runtime.mcpCreateTerminal(ctx, allPerms, map[string]any{"name": "Agent Shell"})
	if err != nil || terminal["cwd"] != dir {
		t.Fatalf("agent-scoped create_terminal = %+v %v, want cwd %s", terminal, err, dir)
	}
	listed, err := runtime.mcpListTerminals(ctx, allPerms, map[string]any{})
	if err != nil {
		t.Fatalf("agent-scoped list_terminals failed: %v", err)
	}
	if terminals, _ := listed["terminals"].([]any); len(terminals) == 0 {
		t.Fatalf("agent-scoped list_terminals did not find default-cwd terminal: %+v", listed)
	}
	if terminalID, _ := terminal["id"].(string); terminalID != "" {
		_, _ = runtime.mcpKillTerminal(ctx, allPerms, map[string]any{"terminalId": terminalID})
	}

	// Detached creation in agent scope omits the parent link.
	scopedCreated, err := runtime.mcpCreateAgent(ctx, allPerms, map[string]any{
		"title": "Scoped Detached", "provider": "mock/ten-second-stream", "initialPrompt": "Hi",
		"detached": true,
	})
	if err != nil || scopedCreated["detached"] != true {
		t.Fatalf("agent-scoped detached create = %+v %v", scopedCreated, err)
	}
	scopedID, _ := scopedCreated["agentId"].(string)
	if record, err := srv.store.GetAgent(scopedID); err != nil || record == nil || record.ParentAgentID != nil {
		t.Fatalf("detached agent retained parent link: %+v err=%v", record, err)
	}
	if scopedID != "" {
		_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": scopedID})
	}
	_, _ = callMCPTool(t, session, "kill_agent", map[string]any{"agentId": agentID})

	// Remote serverId is not advertised or silently misreported as reachable.
	if _, err := runtime.mcpListWorkspaces(map[string]any{"serverId": "srv_remote"}); err == nil ||
		!strings.Contains(err.Error(), "Remote host forwarding is not supported") {
		t.Fatalf("remote serverId error = %v", err)
	}
	listedTools, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listedTools.Tools {
		if tool.Name != "list_agents" && tool.Name != "list_workspaces" && tool.Name != "create_agent" &&
			tool.Name != "inspect_workspace" && tool.Name != "update_workspace" && tool.Name != "send_agent_prompt" {
			continue
		}
		encoded, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(encoded), `"serverId"`) {
			t.Fatalf("%s still advertises serverId: %s", tool.Name, encoded)
		}
	}
}
