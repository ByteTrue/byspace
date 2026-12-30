package main_test

import (
	"encoding/json"
	"github.com/gorilla/websocket"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgentPreferences(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	prefs := record{"agentProfiles": []any{record{"id": "reader", "name": "Reader", "provider": "codex", "systemPrompt": "Read only", "modeId": "read-only"}}, "appendSystemPrompt": "Check results", "metadataGeneration": record{"providers": []any{record{"provider": "codex", "model": "isolated"}}, "instructions": "Short titles"}}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": prefs}, "set_daemon_config_response")
	f.ok("daemon", "reload")
	got := rpc(t, c, record{"type": "get_daemon_config_request"}, "get_daemon_config_response")["config"].(record)
	for k, v := range prefs {
		if !reflect.DeepEqual(got[k], v) {
			t.Fatal(k, got[k])
		}
	}
}
func TestAgentSkills(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	status := rpc(t, c, record{"type": "agent.skills.reconcile.request"}, "agent.skills.reconcile.response")
	if status["state"] != "up-to-date" {
		t.Fatal(status)
	}
	save := record{"type": "agent.skills.save_selection.request", "selection": record{"mode": "custom", "skills": []string{"byspace-advisor"}}}
	confirm := rpc(t, c, save, "agent.skills.save_selection.response")
	if confirm["confirmationRequired"] == nil {
		t.Fatal(confirm)
	}
	save["confirmedRemovals"] = confirm["confirmationRequired"].(record)["removals"]
	rpc(t, c, save, "agent.skills.save_selection.response")
	f.ok("daemon", "reload")
	out := rpc(t, c, record{"type": "list_commands_request", "agentId": "draft", "draftConfig": record{"provider": "codex", "cwd": t.TempDir()}}, "list_commands_response")
	skills := []string{}
	for _, v := range out["commands"].([]any) {
		if v.(record)["kind"] == "skill" {
			skills = append(skills, v.(record)["name"].(string))
		}
	}
	if !reflect.DeepEqual(skills, []string{"byspace-advisor"}) {
		t.Fatal(out)
	}
}
func toolPrompt(name string, args record) string {
	b, _ := json.Marshal(record{"tool": name, "arguments": args})
	return "tool:" + string(b)
}
func waitAgentTool(t *testing.T, c *websocket.Conn, id string, status string) record {
	t.Helper()
	r := rpc(t, c, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 6000}, "wait_for_finish_response")
	if r["status"] != status {
		t.Fatal(r)
	}
	return r
}
func TestAgentToolScope(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	f.ok("daemon", "config", "set", "agents.providers.codex.byspaceTools.disabledTools", `["create_agent"]`)
	f.ok("daemon", "reload")
	req := record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir(), "systemPrompt": "Use the assigned profile."}, "initialPrompt": toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "complete"})}
	a := rpc(t, c, req, "agent.create.response")["agent"].(record)
	id := a["id"].(string)
	r := waitAgentTool(t, c, id, "idle")
	if !strings.Contains(r["lastMessage"].(string), `"success":false`) {
		t.Fatal(r)
	}
	logs := f.ok("agent", "logs", id)["entries"].([]any)
	launch := logs[1].(record)["item"].(record)["text"].(string)
	if !strings.Contains(launch, "Use the assigned profile.") || strings.Contains(launch, "create_agent") || !strings.Contains(launch, "list_profiles") {
		t.Fatal(launch)
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"tools": record{"groups": record{"orchestration": false}}}}, "set_daemon_config_response")
	message(t, c, id, "next", toolPrompt("list_profiles", record{}), "queue")
	r = waitAgentTool(t, c, id, "idle")
	if !strings.Contains(r["lastMessage"].(string), `"success":false`) {
		t.Fatal(r)
	}
}
func answerTool(t *testing.T, c *websocket.Conn, id, decision string) {
	t.Helper()
	r := waitAgentTool(t, c, id, "permission")
	permission := r["final"].(record)["pendingPermissions"].([]any)[0].(record)
	send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "requestId": permission["id"], "agentId": id, "response": record{"behavior": decision}}})
	msg := receive(t, c)["message"].(record)
	if msg["type"] != "agent_permission_resolved" {
		t.Fatal(msg)
	}
}
func settledToolResult(t *testing.T, c *websocket.Conn, id string) record {
	t.Helper()
	for n := 0; n < 200; n++ {
		s := rpc(t, c, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
		if s["status"] == "idle" {
			entries := rpc(t, c, record{"type": "fetch_agent_timeline_request", "agentId": id}, "fetch_agent_timeline_response")["entries"].([]any)
			for i := len(entries) - 1; i >= 0; i-- {
				item := entries[i].(record)["item"].(record)
				if item["type"] != "assistant_message" {
					continue
				}
				var reply, out record
				if json.Unmarshal([]byte(item["text"].(string)), &reply) != nil || reply["success"] != true {
					t.Fatal(item)
				}
				if json.Unmarshal([]byte(reply["contentItems"].([]any)[0].(record)["text"].(string)), &out) != nil {
					t.Fatal(reply)
				}
				return out
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("tool did not complete")
	return nil
}
func TestAgentDelegation(t *testing.T) {
	f, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, b, parent, "idle")
	w := rpc(t, a, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	request := toolPrompt("create_agent", record{"provider": "codex/isolated", "workspaceId": w["id"], "initialPrompt": "wait for approval", "settings": record{"modeId": "read-only"}})
	message(t, a, parent, "delegate", request, "queue")
	answerTool(t, b, parent, "allow")
	result := settledToolResult(t, a, parent)
	child := result["agentId"].(string)
	if result["subscribed"] != true || result["workspaceId"] != w["id"] {
		t.Fatal(result)
	}
	s := waitAgentTool(t, b, child, "permission")["final"].(record)
	if s["labels"].(record)["paseo.parent-agent-id"] != parent {
		t.Fatal(s)
	}
	notices := func() int {
		count := 0
		for _, v := range f.ok("agent", "logs", parent)["entries"].([]any) {
			item := v.(record)["item"].(record)
			if item["type"] == "notification" && strings.Contains(item["message"].(string), child) && strings.Contains(item["message"].(string), "finished") {
				count++
			}
		}
		return count
	}
	if notices() != 0 {
		t.Fatal("premature completion")
	}
	message(t, a, child, "queued", "complete", "queue")
	answerTool(t, b, child, "deny")
	waitAgentTool(t, a, child, "idle")
	if notices() != 1 {
		t.Fatal("missing or repeated settlement", notices())
	}
	message(t, a, parent, "check", toolPrompt("list_agent_subscriptions", record{}), "queue")
	answerTool(t, b, parent, "allow")
	if list := settledToolResult(t, a, parent)["subscriptions"].([]any); len(list) != 1 || list[0].(record)["agentId"] != child {
		t.Fatal(list)
	}
	rpc(t, a, record{"type": "archive_agent_request", "agentId": parent}, "agent_archived")
	got := rpc(t, b, record{"type": "fetch_agent_request", "agentId": child}, "fetch_agent_response")["agent"].(record)
	if got["archivedAt"] != nil || got["labels"].(record)["paseo.parent-agent-id"] != nil {
		t.Fatal(got)
	}
}
