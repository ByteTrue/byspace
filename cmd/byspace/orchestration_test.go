package main_test

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"os"
	"path/filepath"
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
func TestAgentProfileResume(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	set := func(prompt string) {
		rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"appendSystemPrompt": prompt}}, "set_daemon_config_response")
	}
	set("Old host setting.")
	req := record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir(), "systemPrompt": "Assigned profile."}, "initialPrompt": "complete"}
	agent := rpc(t, c, req, "agent.create.response")["agent"].(record)
	id := agent["id"].(string)
	waitAgentTool(t, c, id, "idle")
	if _, ok := agent["systemPrompt"]; ok {
		t.Fatal("private instructions in public snapshot")
	}
	set("Fresh host setting.")
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	message(t, c, id, "verify", "check instructions", "queue")
	if got := waitAgentTool(t, c, id, "idle")["lastMessage"]; got != "instructions preserved" {
		t.Fatalf("resume: %v", got)
	}
}

func TestNativeAgentInstructions(t *testing.T) {
	f, c := toolFixture(t, "pi", "omp", "claude")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"appendSystemPrompt": " Host rule. "}}, "set_daemon_config_response")
	var paths []string
	for _, name := range []string{"pi", "omp", "claude"} {
		t.Run(name, func(t *testing.T) {
			got := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "prompt-" + name, "agent": record{"config": record{"provider": name, "cwd": "", "model": "fast", "systemPrompt": "Profile rule."}, "initialPrompt": "hello", "clientMessageId": "first"}}, "workspace.create.response")
			if got["agent"] == nil {
				t.Fatal(got["error"])
			}
			id := got["agent"].(record)["id"].(string)
			awaitProvider(t, c, id, "idle")
			file, err := os.ReadFile(filepath.Join(filepath.Dir(f.home), name+"-prompt-path"))
			if err != nil {
				t.Fatal("missing system prompt file", err)
			}
			paths = append(paths, string(file))
			if rel, e := filepath.Rel(f.home, string(file)); e != nil || !filepath.IsLocal(rel) {
				t.Fatal("instructions outside private home")
			}
		})
	}
	f.ok("stop")
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("stale instructions after shutdown")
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
func TestClaudeSessionTools(t *testing.T) {
	// Only the actual SDK call should prompt, not Claude's dispatch step.
	_, c := toolFixture(t, "claude")
	got := toolConversation(t, c, "claude", "profiles")
	if got["agent"] == nil {
		t.Fatal(got["error"])
	}
	id := got["agent"].(record)["id"].(string)
	answerTool(t, c, id, "allow")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "profiles") {
		t.Fatal(r)
	}
	message(t, c, id, "deny", "profiles", "queue")
	answerTool(t, c, id, "deny")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "Tool denied") {
		t.Fatal(r)
	}
}
func TestOmpSessionTools(t *testing.T) {
	_, c := toolFixture(t, "omp")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
	got := toolConversation(t, c, "omp", "profiles")
	id := got["agent"].(record)["id"].(string)
	answerTool(t, c, id, "allow")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "profiles") {
		t.Fatal(r)
	}
	message(t, c, id, "deny", "profiles", "queue")
	answerTool(t, c, id, "deny")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "Tool denied") {
		t.Fatal(r)
	}
	message(t, c, id, "cancel", "cancel profiles", "queue")
	awaitProvider(t, c, id, "idle")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "Tool denied") {
		t.Fatal(r)
	}
}
func TestPiSessionTools(t *testing.T) {
	_, c := toolFixture(t, "pi")
	got := rpc(t, c, record{"type": "agent.create.request", "config": record{"provider": "pi", "cwd": t.TempDir(), "model": "fast"}, "initialPrompt": "profiles"}, "agent.create.response")
	if got["agent"] == nil {
		t.Fatal(got["error"])
	}
	id := got["agent"].(record)["id"].(string)
	answerTool(t, c, id, "allow")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), `"success":true`) {
		t.Fatal(r)
	}
	message(t, c, id, "second", "profiles", "queue")
	answerTool(t, c, id, "deny")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), `"success":false`) {
		t.Fatal(r)
	}
	message(t, c, id, "revoked", "profiles", "queue")
	waitAgentTool(t, c, id, "permission")
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"tools": record{"groups": record{"orchestration": false}}}}, "set_daemon_config_response")
	answerTool(t, c, id, "allow")
	if r := waitAgentTool(t, c, id, "idle"); !strings.Contains(r["lastMessage"].(string), "no longer allowed") {
		t.Fatal(r)
	}
	message(t, c, id, "after", "profiles", "queue")
	waitAgentTool(t, c, id, "idle")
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
				if strings.Contains(item["message"].(string), "Denied") {
					t.Fatal("empty final turn borrowed an earlier reply", item)
				}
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
	message(t, a, child, "again", "wait for approval", "queue")
	answerTool(t, b, child, "deny")
	waitAgentTool(t, a, child, "idle")
	foundReply := false
	for _, raw := range f.ok("agent", "logs", parent)["entries"].([]any) {
		item := raw.(record)["item"].(record)
		if item["type"] == "notification" && strings.HasSuffix(item["message"].(string), "finished.\n\n<agent-response>\nDenied\n</agent-response>") {
			foundReply = true
		}
	}
	if !foundReply {
		t.Fatal("missing reply from current turn")
	}
	for _, limit := range []int{1, 201} {
		message(t, a, parent, fmt.Sprintf("activity-%d", limit), toolPrompt("get_agent_activity", record{"agentId": child, "limit": limit}), "queue")
		answerTool(t, b, parent, "allow")
		activity := settledToolResult(t, a, parent)
		content, _ := activity["content"].(string)
		if activity["agentId"] != child || activity["currentModeId"] != "read-only" || activity["updateCount"] != float64(5) || !strings.HasSuffix(content, "Denied") {
			t.Fatal(activity)
		}
		if limit == 1 && content != "Showing 1 of 5 activities (limited to 1)\n\nDenied" || limit > 1 && !strings.Contains(content, "[User] complete") {
			t.Fatal(content)
		}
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
func TestAgentChildPermission(t *testing.T) {
	f, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	message(t, a, parent, "delegate", toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "wait for approval"}), "queue")
	answerTool(t, b, parent, "allow")
	child := settledToolResult(t, a, parent)["agentId"].(string)
	pending := waitAgentTool(t, b, child, "permission")["final"].(record)["pendingPermissions"].([]any)[0].(record)
	request := pending["id"].(string)
	notified := false
	for _, raw := range f.ok("agent", "logs", parent)["entries"].([]any) {
		item := raw.(record)["item"].(record)
		if item["type"] == "notification" {
			body := item["message"].(string)
			notified = strings.Contains(body, "<permission-request>") && strings.Contains(body, request) && strings.Contains(body, "fixture")
		}
	}
	if !notified {
		t.Fatal("missing child request details")
	}
	respond := toolPrompt("respond_to_permission", record{"agentId": child, "requestId": request, "response": record{"behavior": "deny"}})
	if got := message(t, a, parent, "respond", respond, "queue"); got["accepted"] != true {
		t.Fatal(got)
	}
	waitAgentTool(t, b, parent, "permission")
	waitAgentTool(t, b, child, "permission")
	answerTool(t, b, parent, "allow")
	if out := settledToolResult(t, a, parent); out["success"] != true {
		t.Fatal(out)
	}
	if final := waitAgentTool(t, b, child, "idle"); final["lastMessage"] != "Denied" {
		t.Fatal(final)
	}

	// A provider may reuse request IDs. An old confirmation must not resolve
	// a different pending request even on the same agent.
	message(t, a, child, "second", "wait for approval", "queue")
	waitAgentTool(t, b, child, "permission")
	message(t, a, parent, "stale", respond, "queue")
	waitAgentTool(t, b, parent, "permission")
	answerTool(t, b, child, "deny")
	waitAgentTool(t, b, child, "idle")
	message(t, a, child, "third", "wait for approval", "queue")
	waitAgentTool(t, b, child, "permission")
	answerTool(t, b, parent, "allow")
	// The child is still pending, so the parent is idle but waiting on it.
	for i := 0; i < 100; i++ {
		state := rpc(t, b, record{"type": "fetch_agent_request", "agentId": parent}, "fetch_agent_response")["agent"].(record)
		if state["status"] == "idle" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	entries := f.ok("agent", "logs", parent)["entries"].([]any)
	if text, _ := entries[len(entries)-1].(record)["item"].(record)["text"].(string); !strings.Contains(text, "permission request changed") {
		t.Fatal(text)
	}
	waitAgentTool(t, b, child, "permission")
	answerTool(t, b, child, "deny")
}

func TestAgentDetachedSubscription(t *testing.T) {
	f, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	call := func(id, key, name string, args record) record {
		t.Helper()
		if r := message(t, a, id, key, toolPrompt(name, args), "queue"); r["accepted"] != true {
			t.Fatal(r)
		}
		answerTool(t, b, id, "allow")
		return settledToolResult(t, a, id)
	}
	child := call(parent, "create", "create_agent", record{"provider": "codex/isolated", "initialPrompt": "complete"})["agentId"].(string)
	waitAgentTool(t, a, child, "idle")
	if sub := call(parent, "independent", "subscribe_agent", record{"agentId": child}); sub["subscription"].(record)["boundToParent"] != false {
		t.Fatal(sub)
	}
	if r := rpc(t, a, record{"type": "agent.detach.request", "agentId": child}, "agent.detach.response"); r["accepted"] != true {
		t.Fatal(r)
	}
	f.ok("restart")
	addr := f.ok("status")["listen"].(string)
	a, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	b, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if subs := call(parent, "subs", "list_agent_subscriptions", record{})["subscriptions"].([]any); len(subs) != 1 || subs[0].(record)["agentId"] != child {
		t.Fatal(subs)
	}
	if r := call(parent, "followup", "send_agent_prompt", record{"agentId": child, "prompt": "complete"}); r["subscribed"] != true {
		t.Fatal(r)
	}
	waitAgentTool(t, a, child, "idle")
	rpc(t, b, record{"type": "archive_agent_request", "agentId": parent}, "agent_archived")
	got := rpc(t, a, record{"type": "fetch_agent_request", "agentId": child}, "fetch_agent_response")["agent"].(record)
	if got["archivedAt"] != nil || got["labels"].(record)["paseo.parent-agent-id"] != nil {
		t.Fatal(got)
	}
}
func TestChildTimelinePages(t *testing.T) {
	f, a, _, parent := conversation(t, "child observation")
	waitAgentTool(t, a, parent, "idle")
	addr := f.ok("restart")["listen"].(string)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if info["features"].(record)["projectedSubagentTimeline"] != true {
		t.Fatal("SDK cannot open child timeline")
	}
	page := func(id, direction string, cursor any) record {
		return rpc(t, c, record{"type": "agent.provider_subagents.timeline.get.request", "parentAgentId": parent, "subagentId": id, "direction": direction, "cursor": cursor, "limit": 1}, "agent.provider_subagents.timeline.get.response")
	}
	last := page("native-review", "tail", nil)
	row := func(p record) record {
		rows := p["rows"].([]any)
		if len(rows) != 1 || p["projection"] != "projected" || rows[0].(record)["seqEnd"] != p["endCursor"].(record)["seq"] {
			t.Fatal(p)
		}
		return rows[0].(record)["item"].(record)
	}
	if row(last)["text"] != "Reviewed." || last["hasOlder"] != true || last["descriptor"].(record)["status"] != "completed" {
		t.Fatal(last)
	}
	first := page("native-review", "before", last["startCursor"])
	if row(first)["text"] != "Review only" || row(first)["type"] != "user_message" || first["hasNewer"] != true {
		t.Fatal(first)
	}
	if p := page("native-review", "after", last["endCursor"]); len(p["rows"].([]any)) != 0 {
		t.Fatal(p)
	}
	if p := page("native-review", "after", record{"epoch": "old", "seq": 99}); p["reset"] != true || row(p)["text"] != "Reviewed." {
		t.Fatal(p)
	}
	if p := page("missing", "tail", nil); p["error"] == nil || p["descriptor"] != nil {
		t.Fatal(p)
	}
}

func TestAgentNativeObservation(t *testing.T) {
	f, a, b, parent := conversation(t, "child observation")
	waitAgentTool(t, a, parent, "idle")
	list := func(archived bool) []any {
		return rpc(t, b, record{"type": "agent.provider_subagents.list.request", "parentAgentId": parent, "includeArchived": archived}, "agent.provider_subagents.list.response")["subagents"].([]any)
	}
	children := list(false)
	if len(children) != 1 || children[0].(record)["status"] != "completed" || len(f.ok("agent", "ls")["entries"].([]any)) != 1 {
		t.Fatal(children)
	}
	id := children[0].(record)["id"]
	rpc(t, a, record{"type": "agent.provider_subagents.archive.request", "parentAgentId": parent, "subagentIds": []any{id}}, "agent.provider_subagents.archive.response")
	if len(list(false)) != 0 || len(list(true)) != 1 {
		t.Fatal("incorrect archive visibility")
	}
	timeline := rpc(t, b, record{"type": "agent.provider_subagents.timeline.get.request", "parentAgentId": parent, "subagentId": id}, "agent.provider_subagents.timeline.get.response")
	if timeline["descriptor"].(record)["archivedAt"] == nil || len(timeline["rows"].([]any)) != 2 || timeline["rows"].([]any)[1].(record)["item"].(record)["text"] != "Reviewed." {
		t.Fatal(timeline)
	}
}
func TestAgentWatchCycle(t *testing.T) {
	f, a, b, one := conversation(t, "complete")
	waitAgentTool(t, b, one, "idle")
	two := rpc(t, b, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir(), "modeId": "read-only"}, "initialPrompt": "complete"}, "agent.create.response")["agent"].(record)["id"].(string)
	waitAgentTool(t, a, two, "idle")
	for _, pair := range [][2]string{{one, two}, {two, one}} {
		message(t, a, pair[0], "link", toolPrompt("subscribe_agent", record{"agentId": pair[1]}), "queue")
		answerTool(t, b, pair[0], "allow")
		settledToolResult(t, a, pair[0])
	}
	waitAgentTool(t, b, one, "idle")
	waitAgentTool(t, a, two, "idle")
	before := len(f.ok("agent", "logs", one)["entries"].([]any))
	message(t, b, two, "background", "background", "queue")
	var work record
	for n := 0; n < 200; n++ {
		items := rpc(t, a, record{"type": "agent.background_work.list.request", "agentId": two}, "agent.background_work.list.response")["items"].([]any)
		if len(items) > 0 {
			work = items[0].(record)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if work == nil {
		t.Fatal("missing background work")
	}
	if r := rpc(t, a, record{"type": "wait_for_finish_request", "agentId": one, "timeoutMs": 50}, "wait_for_finish_response"); r["status"] != "timeout" {
		t.Fatal(r)
	}
	if r := rpc(t, b, record{"type": "agent.background_work.stop.request", "agentId": two, "itemId": work["id"], "stopToken": work["stopToken"]}, "agent.background_work.stop.response"); r["error"] != nil {
		t.Fatal(r)
	}
	waitAgentTool(t, a, one, "idle")
	waitAgentTool(t, b, two, "idle")
	if entries := f.ok("agent", "logs", one)["entries"].([]any); len(entries) != before+1 || entries[before].(record)["item"].(record)["type"] != "notification" {
		t.Fatal("wanted exactly one notice", before, len(entries))
	}
}
func TestAgentBackgroundVisibility(t *testing.T) {
	_, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, b, parent, "idle")
	message(t, a, parent, "start", toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "complete", "background": true}), "queue")
	answerTool(t, b, parent, "allow")
	child := settledToolResult(t, a, parent)["agentId"].(string)
	waitAgentTool(t, a, child, "idle")
	list := func(background bool) int {
		return len(rpc(t, a, record{"type": "fetch_agents_request", "filter": record{"includeBackground": background}}, "fetch_agents_response")["entries"].([]any))
	}
	if list(false) != 1 || list(true) != 2 {
		t.Fatal("background child visible in ordinary directory")
	}
	rpc(t, a, record{"type": "archive_agent_request", "agentId": parent}, "agent_archived")
	if list(true) != 0 {
		t.Fatal("same workspace child not archived")
	}
}
func TestAgentScopedCommands(t *testing.T) {
	f, a, b, id := conversation(t, "complete")
	waitAgentTool(t, b, id, "idle")
	prompts := filepath.Join(filepath.Dir(f.home), "codex-home", "prompts")
	if err := os.MkdirAll(prompts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prompts, "review-qa.md"), []byte("---\r\ndescription: Profile prompt\r\n---\r\n$1 $TASK"), 0600); err != nil {
		t.Fatal(err)
	}
	result := rpc(t, a, record{"type": "list_commands_request", "agentId": id}, "list_commands_response")
	if result["requestId"] != "call" {
		t.Errorf("unmatched response: %v", result["requestId"])
	}
	names := map[string]bool{}
	for _, v := range result["commands"].([]any) {
		names[v.(record)["name"].(string)] = true
	}
	if !names["compact"] || !names["goal"] || !names["local-review"] || names["disabled"] || !names["prompts:review-qa"] {
		t.Fatal(names)
	}
	cwd := f.ok("agent", "ls")["entries"].([]any)[0].(record)["agent"].(record)["cwd"].(string)
	draft := func(dir string) []any {
		return rpc(t, a, record{"type": "list_commands_request", "agentId": "draft", "draftConfig": record{"provider": "codex", "cwd": filepath.ToSlash(dir)}}, "list_commands_response")["commands"].([]any)
	}
	if got := draft(cwd); !reflect.DeepEqual(got, result["commands"]) {
		t.Fatalf("draft commands: %v", got)
	}
	for _, raw := range draft(t.TempDir()) {
		if raw.(record)["name"] == "local-review" {
			t.Fatal("unregistered directory queried")
		}
	}
	if r := message(t, a, id, "review", `/prompts:review-qa TASK="observation" child`, "queue"); r["accepted"] != true {
		t.Fatal(r)
	}
	waitAgentTool(t, b, id, "idle")
	if r := message(t, a, id, "skills", "/local-review, /local-review /disabled /local-review/api", "queue"); r["accepted"] != true {
		t.Fatal(r)
	}
	waitAgentTool(t, b, id, "idle")
}

func TestAgentToolRecheck(t *testing.T) {
	f, a, b, id := conversation(t, toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "complete"}))
	waitAgentTool(t, b, id, "permission")
	rpc(t, a, record{"type": "set_daemon_config_request", "config": record{"tools": record{"enabled": false}}}, "set_daemon_config_response")
	answerTool(t, b, id, "allow")
	final := waitAgentTool(t, b, id, "idle")
	if !strings.Contains(final["lastMessage"].(string), "no longer allowed") || len(f.ok("agent", "ls")["entries"].([]any)) != 1 {
		t.Fatal(final)
	}
}
func TestAgentBackgroundAlone(t *testing.T) {
	f, addr := codexFixture(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	r := rpc(t, c, record{"type": "agent.create.request", "background": true, "config": record{"provider": "codex", "cwd": t.TempDir()}, "initialPrompt": "complete"}, "agent.create.response")
	if r["error"] != nil {
		t.Fatal(r["error"])
	}
	waitAgentTool(t, c, r["agent"].(record)["id"].(string), "idle")
	if got := rpc(t, c, record{"type": "fetch_agents_request"}, "fetch_agents_response"); len(got["entries"].([]any)) != 0 {
		t.Fatal(got)
	}
}
func TestAgentDiscoverForDelegation(t *testing.T) {
	_, a, b, id := conversation(t, "complete")
	waitAgentTool(t, a, id, "idle")
	// "Design" alone is a subsequence of the Windows Temp path and test name.
	w := rpc(t, a, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "title": "Design 设计稿"}, "workspace.create.response")["workspace"].(record)
	message(t, a, id, "ws", toolPrompt("list_workspaces", record{"query": "Design 设计稿"}), "queue")
	answerTool(t, b, id, "allow")
	list := settledToolResult(t, a, id)["workspaces"].([]any)
	if len(list) != 1 || list[0].(record)["workspaceId"] != w["id"] {
		t.Fatal(list)
	}
	message(t, a, id, "dir", toolPrompt("list_workspaces", record{"cwd": filepath.ToSlash(w["workspaceDirectory"].(string))}), "queue")
	answerTool(t, b, id, "allow")
	list = settledToolResult(t, a, id)["workspaces"].([]any)
	if len(list) != 1 || list[0].(record)["workspaceId"] != w["id"] {
		t.Fatal(list)
	}
	message(t, a, id, "agents", toolPrompt("list_agents", record{"limit": 1}), "queue")
	answerTool(t, b, id, "allow")
	agents := settledToolResult(t, b, id)["agents"].([]any)
	if len(agents) != 1 || agents[0].(record)["agentId"] != id {
		t.Fatal(agents)
	}
}
func TestAgentScopeRevokedInQueue(t *testing.T) {
	_, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	child := rpc(t, a, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir(), "modeId": "read-only"}, "initialPrompt": "wait for approval"}, "agent.create.response")["agent"].(record)["id"].(string)
	waitAgentTool(t, b, child, "permission")
	message(t, a, parent, "send", toolPrompt("send_agent_prompt", record{"agentId": child, "prompt": "complete"}), "queue")
	answerTool(t, b, parent, "allow")
	settledToolResult(t, a, parent)
	rpc(t, a, record{"type": "set_daemon_config_request", "config": record{"tools": record{"enabled": false}}}, "set_daemon_config_response")
	answerTool(t, b, child, "deny")
	waitAgentTool(t, a, child, "idle")
	q := queue(t, b, child)
	if q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal("revoked queued prompt dispatched", q)
	}
}

func TestCodexLiveCommands(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	for _, text := range []string{"/goal pause", "/compact", "/goal clear"} {
		for _, c := range []*websocket.Conn{a, b} {
			if r := message(t, c, id, text, text, "steer"); r["disposition"] != "out_of_band" {
				t.Fatal(r)
			}
		}
	}
	if r := message(t, a, id, "more", "same turn", "steer"); r["disposition"] != "steered" {
		t.Fatal(r)
	}
	logs := f.ok("agent", "logs", id)["entries"].([]any)
	if len(logs) != 8 || logs[2].(record)["item"].(record)["text"] != "Goal paused." || logs[4].(record)["item"].(record)["text"] != "Compaction requested." || logs[6].(record)["item"].(record)["text"] != "Goal cleared." {
		t.Fatal(logs)
	}
	if r := rpc(t, a, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); r["error"] != nil {
		t.Fatal(r)
	}
}

func TestAgentCommandDelivery(t *testing.T) {
	f, a, b, id := conversation(t, "complete")
	waitAgentTool(t, a, id, "idle")
	for _, text := range []string{"/compact", "/goal pause", "/goal clear"} {
		if r := message(t, a, id, text, text, "queue"); r["accepted"] != true {
			t.Fatal(r)
		}
		waitAgentTool(t, b, id, "idle")
	}
	entries := f.ok("agent", "logs", id)["entries"].([]any)
	last := entries[len(entries)-1].(record)["item"].(record)
	if last["text"] != "Goal cleared." {
		t.Fatal(last)
	}
}

func TestAgentConfigEventOwnership(t *testing.T) {
	f, addr := startPrivate(t)
	writer, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	reader, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	subscribe := func() string {
		return rpc(t, reader, record{"type": "session.events.set_subscription.request", "events": []string{"status.daemon_config_changed"}}, "session.events.set_subscription.response")["subscriptionId"].(string)
	}
	first, second := subscribe(), subscribe()
	patch := func(profiles []record) {
		rpc(t, writer, record{"type": "set_daemon_config_request", "config": record{"agentProfiles": profiles}}, "set_daemon_config_response")
	}
	patch([]record{{"id": "sample", "name": "Reader", "provider": "codex"}})
	seen := map[string]bool{}
	for range 2 {
		payload := receive(t, reader)["message"].(record)["payload"].(record)
		id, _ := payload["subscriptionId"].(string)
		if id == "" || seen[id] || id != first && id != second {
			t.Fatal("missing or duplicate event subscription", id)
		}
		seen[id] = true
	}
	rpc(t, reader, record{"type": "subscription.release.request", "subscriptionId": first}, "subscription.release.response")
	patch([]record{})
	payload := receive(t, reader)["message"].(record)["payload"].(record)
	if payload["subscriptionId"] != second || len(payload["config"].(record)["agentProfiles"].([]any)) != 0 {
		t.Fatal(payload)
	}
}

func TestAgentWatchRevokedImmediately(t *testing.T) {
	_, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	message(t, a, parent, "create", toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "wait for approval"}), "queue")
	answerTool(t, b, parent, "allow")
	child := settledToolResult(t, a, parent)["agentId"].(string)
	waitAgentTool(t, b, child, "permission")
	check := func(count float64) {
		t.Helper()
		s := rpc(t, a, record{"type": "fetch_agent_request", "agentId": parent}, "fetch_agent_response")["agent"].(record)
		if s["waitingOn"] != count {
			t.Fatal("unexpected active subscriptions", s["waitingOn"], count)
		}
	}
	check(1)
	for _, enabled := range []bool{false, true} {
		rpc(t, a, record{"type": "set_daemon_config_request", "config": record{"tools": record{"groups": record{"orchestration": enabled}}}}, "set_daemon_config_response")
		check(0)
	}
	message(t, a, parent, "subs", toolPrompt("list_agent_subscriptions", record{}), "queue")
	answerTool(t, b, parent, "allow")
	if subs := settledToolResult(t, a, parent)["subscriptions"].([]any); len(subs) != 0 {
		t.Fatal(subs)
	}
}

func TestAgentArchiveObservedChild(t *testing.T) {
	_, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	call := func(key, name string, args record) record {
		t.Helper()
		message(t, a, parent, key, toolPrompt(name, args), "queue")
		answerTool(t, b, parent, "allow")
		return settledToolResult(t, a, parent)
	}
	child := call("child", "create_agent", record{"provider": "codex/isolated", "initialPrompt": "complete"})["agentId"].(string)
	waitAgentTool(t, b, child, "idle")
	args := record{"agentId": child}
	if got := call("archive", "archive_agent", args); got["success"] != true {
		t.Fatal(got)
	}
	if got := call("closed", "get_agent_status", args); got["status"] != "closed" || got["snapshot"].(record)["archivedAt"] == nil {
		t.Fatal(got)
	}
	if got := call("subscriptions", "list_agent_subscriptions", record{}); len(got["subscriptions"].([]any)) != 0 {
		t.Fatal(got)
	}
}

func TestAgentReadOnlyProviderDirectory(t *testing.T) {
	_, a, b, parent := conversation(t, toolPrompt("list_providers", record{}))
	answerTool(t, b, parent, "allow")
	providers := settledToolResult(t, a, parent)["providers"].([]any)
	found := false
	for _, v := range providers {
		row := v.(record)
		if row["id"] == "codex" && row["status"] == "available" && len(row["modes"].([]any)) > 0 {
			found = true
		}
		if row["command"] != nil || row["env"] != nil || row["signInCommand"] != nil {
			t.Fatal("private provider fields leaked")
		}
	}
	if !found {
		t.Fatal(providers)
	}
	rpc(t, a, record{"type": "list_provider_models_request", "provider": "codex"}, "list_provider_models_response")
	message(t, a, parent, "cached", toolPrompt("list_models", record{"provider": "codex"}), "queue")
	answerTool(t, b, parent, "allow")
	if models := settledToolResult(t, a, parent)["models"].([]any); len(models) == 0 {
		t.Fatal(models)
	}
}

func TestAgentWatchDoesNotFollowProvider(t *testing.T) {
	_, a, b, parent := conversation(t, "complete")
	waitAgentTool(t, a, parent, "idle")
	rpc(t, a, record{"type": "set_daemon_config_request", "config": record{"providers": record{"codex-next": record{"extends": "codex", "label": "Alternate", "enabled": true}}}}, "set_daemon_config_response")
	message(t, a, parent, "spawn", toolPrompt("create_agent", record{"provider": "codex/isolated", "initialPrompt": "wait for approval"}), "queue")
	answerTool(t, b, parent, "allow")
	child := settledToolResult(t, a, parent)["agentId"].(string)
	waitAgentTool(t, b, child, "permission")
	sw := record{"type": "agent.provider.switch.request", "agentId": parent, "provider": "codex-next", "modeId": "read-only"}
	changed := rpc(t, a, sw, "agent.provider.switch.response")
	if changed["accepted"] != true || changed["agent"].(record)["waitingOn"] != float64(0) {
		t.Fatal("stale grant after provider change", changed["error"])
	}
	message(t, a, parent, "subscriptions", toolPrompt("list_agent_subscriptions", record{}), "queue")
	answerTool(t, b, parent, "allow")
	if list := settledToolResult(t, a, parent)["subscriptions"].([]any); len(list) != 0 {
		t.Fatal(list)
	}
}

func TestAgentHotPolicyDoesNotReviveApproval(t *testing.T) {
	f, a, b, id := conversation(t, toolPrompt("list_profiles", record{}))
	waitAgentTool(t, b, id, "permission")
	for _, v := range []string{"false", "true"} {
		f.ok("daemon", "config", "set", "agents.providers.codex.byspaceTools.enabled", v)
		f.ok("daemon", "reload")
		providers := rpc(t, a, record{"type": "get_daemon_config_request"}, "get_daemon_config_response")["config"].(record)["providers"].(record)
		codex, _ := providers["codex"].(record)
		policy, _ := codex["paseoTools"].(record)
		if policy["enabled"] != (v == "true") {
			t.Fatal("stale policy", policy)
		}
	}
	answerTool(t, b, id, "allow")
	if last := waitAgentTool(t, a, id, "idle")["lastMessage"].(string); !strings.Contains(last, "no longer allowed") {
		t.Fatal(last)
	}
}
