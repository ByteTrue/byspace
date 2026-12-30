package server

import (
	"slices"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAgentMCPHeartbeat(t *testing.T) {
	s, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	setDaemonPassword(t, s, "fixture")
	ws := idleTestWorkspace(t, s, t.TempDir())
	rec := idleTestAgentRecord(ws, newAgentID(), "mock", time.Now())
	idleTestRegister(t, s, rec, &idleStubSession{})
	agentToken, err := s.issueAgentMCPToken(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := ts.URL + agentMCPEndpointPath
	// A broad external token has no Agent identity. A normal injected
	// capability has identity, but no automation.manage grant.
	for _, tc := range []struct{ url, token string }{{ts.URL + "/mcp", token}, {endpoint, agentToken}, {endpoint, "fixture"}} {
		client, closeClient := connectMCPToolClient(t, tc.url, tc.token)
		tools := mcpToolNames(t, client)
		closeClient()
		if slices.Contains(tools, "create_heartbeat") || slices.Contains(tools, "delete_heartbeat") {
			t.Fatal("unexpected self tools", tools)
		}
	}
	client, closeClient := connectMCPToolClient(t, endpoint+"?callerAgentId="+rec.ID, "fixture")
	defer closeClient()
	names := mcpToolNames(t, client)
	if !slices.Contains(names, "create_heartbeat") || !slices.Contains(names, "delete_heartbeat") {
		t.Fatal("missing authorized self tools", names)
	}
	rules := cloneMCPPermissionRules(mcpToolPermissionRules)
	rules["create_heartbeat"] = mcpToolPermissionRule{permission: "automation.manage", operations: []string{"schedule.create.request"}}
	rules["delete_heartbeat"] = mcpToolPermissionRule{permission: "automation.manage", operations: []string{"schedule.delete.request"}}
	for _, name := range []string{"subscribe_agent", "unsubscribe_agent", "list_agent_subscriptions"} {
		rules[name] = mcpToolPermissionRule{permission: "workspace.write", operations: []string{"agent.subscription.update.request"}, readOnly: name == "list_agent_subscriptions"}
	}
	for _, name := range []string{"subscribe_change_request", "unsubscribe_change_request"} {
		rules[name] = mcpToolPermissionRule{permission: "workspace.write", operations: []string{"agent.change_watch.set.request"}}
	}
	defs := append(mcpToolDefs(), mcpHeartbeatTools...)
	if problems := validateMCPToolPermissions(names, append(defs, mcpSubscriptionTools...), rules, authz.InboundPermission, authz.DaemonPermissions); len(problems) > 0 {
		t.Fatal(problems)
	}
	invalid, callErr := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_heartbeat", Arguments: map[string]any{"agentId": "other", "prompt": "spoof", "cron": "0 9 * * *"}})
	if callErr == nil && !invalid.IsError {
		t.Fatal("accepted explicit caller override")
	}
	input := map[string]any{"name": "check", "prompt": "ready?", "cron": "15 8 * * *", "timezone": "Asia/Shanghai", "maxRuns": 2, "expiresIn": "1h"}
	res, created := callMCPTool(t, client, "create_heartbeat", input)
	if res.IsError {
		t.Fatal(mcpErrorText(res))
	}
	id := created["id"].(string)
	beat, err := s.schedules.Inspect(id)
	if err != nil || beat.Target.Type != "agent" || beat.Target.AgentID != rec.ID || beat.Cadence.Timezone != "Asia/Shanghai" || beat.ExpiresAt == nil || beat.MaxRuns == nil || *beat.MaxRuns != 2 {
		t.Fatal(beat, err)
	}
	input["prompt"] = "still ready?"
	res, updated := callMCPTool(t, client, "create_heartbeat", input)
	if res.IsError || updated["id"] != id || updated["prompt"] != "still ready?" {
		t.Fatal(updated, mcpErrorText(res))
	}
	_, job := callMCPTool(t, client, "create_schedule", map[string]any{"name": "check", "prompt": "ordinary", "cron": "15 8 * * *", "provider": "mock", "cwd": ws.Cwd})
	ordinary := job["id"].(string)
	res, _ = callMCPTool(t, client, "delete_heartbeat", map[string]any{"id": ordinary})
	if !res.IsError {
		t.Fatal("deleted an ordinary schedule")
	}
	sibling := createTestHeartbeat(t, s.schedules, newAgentID())
	res, _ = callMCPTool(t, client, "delete_heartbeat", map[string]any{"id": sibling})
	if !res.IsError {
		t.Fatal("deleted a different Agent's heartbeat")
	}
	res, out := callMCPTool(t, client, "delete_heartbeat", map[string]any{"id": id})
	if res.IsError || out["success"] != true {
		t.Fatal(out, mcpErrorText(res))
	}
	remaining, err := s.schedules.List()
	if err != nil || len(remaining) != 2 {
		t.Fatal(remaining, err)
	}
	for _, row := range remaining {
		if row.ID != ordinary && row.ID != sibling {
			t.Fatalf("unexpected schedule: %s", row.ID)
		}
	}
}
