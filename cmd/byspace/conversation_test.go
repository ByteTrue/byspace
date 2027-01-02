package main_test

import (
	"crypto/ed25519"
	"fmt"
	"github.com/gorilla/websocket"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func conversation(t *testing.T, prompt string) (*fixture, *websocket.Conn, *websocket.Conn, string) {
	f, addr := codexFixture(t)
	device := func() *websocket.Conn {
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		c.SetReadDeadline(time.Now().Add(35 * time.Second))
		return c
	}
	c, b := device(), device()
	got := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "session", "agent": record{"config": record{"provider": "codex", "cwd": ""}, "initialPrompt": prompt, "clientMessageId": "first"}}, "workspace.create.response")
	return f, c, b, got["agent"].(record)["id"].(string)
}
func message(t *testing.T, c *websocket.Conn, id, key, text, behavior string) record {
	t.Helper()
	return rpc(t, c, record{"type": "send_agent_message_request", "agentId": id, "messageId": key, "text": text, "activeTurnBehavior": behavior}, "send_agent_message_response")
}
func queue(t *testing.T, c *websocket.Conn, id string) record {
	t.Helper()
	return rpc(t, c, record{"type": "agent.queue.sync.request", "args": record{"agentId": id}}, "agent.queue.sync.response")["snapshot"].(record)
}
func TestConversationQueueReceipt(t *testing.T) {
	_, a, b, id := conversation(t, "wait for approval")
	for _, device := range []*websocket.Conn{a, b} {
		if r := message(t, device, id, "draft", "queued", "queue"); r["deliveryStatus"] != "queued" || r["messageId"] != "draft" {
			t.Fatal(r)
		}
	}
	if r := message(t, b, id, "draft", "changed", "queue"); r["accepted"] != false {
		t.Fatal(r)
	}
	if q := queue(t, b, id); len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
	req := record{"type": "agent.queue.withdraw.request", "agentId": id, "messageId": "draft"}
	if r := rpc(t, b, req, "agent.queue.withdraw.response"); r["withdrawn"] != true || r["item"].(record)["text"] != "queued" {
		t.Fatal(r)
	}
	if r := rpc(t, a, req, "agent.queue.withdraw.response"); r["withdrawn"] != false || r["item"] != nil {
		t.Fatal(r)
	}
	if len(queue(t, a, id)["items"].([]any)) != 0 {
		t.Fatal("withdrawn prompt retained")
	}
}
func TestConversationControl(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	for _, c := range []*websocket.Conn{a, b} {
		if r := message(t, c, id, "steer", "same turn", "steer"); r["disposition"] != "steered" {
			t.Fatal(r)
		}
	}
	if r := message(t, b, id, "next", "hold", "queue"); r["deliveryStatus"] != "queued" {
		t.Fatal(r)
	}
	if r := rpc(t, a, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); r["agent"].(record)["status"] != "idle" {
		t.Fatal(r)
	}
	if q := queue(t, b, id); q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
	if r := rpc(t, b, record{"type": "agent.queue.promote.request", "agentId": id, "messageId": "next", "activeTurnBehavior": "interrupt"}, "agent.queue.promote.response"); r["promoted"] != true {
		t.Fatal(r)
	}
	if r := message(t, a, id, "replace", "hold", "interrupt"); r["disposition"] != "turn_started" {
		t.Fatal(r)
	}
	if rows := f.ok("agent", "logs", id)["entries"].([]any); len(rows) != 4 {
		t.Fatal(rows)
	}
}
func TestConversationInterruptUncertain(t *testing.T) {
	for _, why := range []string{"ignore", "interrupt-reject"} {
		t.Run(why, func(t *testing.T) {
			f, a, b, id := conversation(t, why)
			if r := message(t, b, id, "replace", "hold", "interrupt"); r["accepted"] != false || r["error"] == nil {
				t.Fatal(r)
			}
			if rows := f.ok("agent", "logs", id)["entries"].([]any); len(rows) != 1 {
				t.Fatal(rows)
			}
			if r := rpc(t, a, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response"); r["agent"].(record)["status"] != "running" {
				t.Fatal(r)
			}
		})
	}
}
func TestConversationGap(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	message(t, a, id, "later", "second Second", "steer")
	cursor := record{"epoch": id, "seq": 1}
	sub := rpc(t, b, record{"type": "agent.timeline.set_subscription.request", "agentIds": []string{id}, "cursors": record{id: cursor}}, "agent.timeline.set_subscription.response")
	if check, _ := sub["timelines"].(record); check[id] != "behind" {
		t.Fatal(sub)
	}
	after := rpc(t, b, record{"type": "fetch_agent_timeline_request", "agentId": id, "direction": "after", "cursor": cursor}, "fetch_agent_timeline_response")
	if len(after["entries"].([]any)) != 1 || after["hasNewer"] != false {
		t.Fatal(after)
	}
	if got := rpc(t, b, record{"type": "agent.timeline.search.request", "agentId": id, "query": "Second", "cursor": 0}, "agent.timeline.search.response"); got["locations"].([]any)[0].(record)["count"] != float64(2) {
		t.Fatal(got)
	}
	if got := rpc(t, b, record{"type": "agent.timeline.list_prompts.request", "agentId": id}, "agent.timeline.list_prompts.response"); len(got["prompts"].([]any)) != 2 {
		t.Fatal(got)
	}
	if got := rpc(t, b, record{"type": "agent.fork_context.request", "agentId": id, "boundaryCursor": cursor}, "agent.fork_context.response"); got["itemCount"] != float64(1) || got["attachment"].(record)["contextKind"] != "chat_history" {
		t.Fatal(got)
	}
	cursor["epoch"] = "lost"
	if got := rpc(t, b, record{"type": "agent.fork_context.request", "agentId": id, "boundaryCursor": cursor}, "agent.fork_context.response"); got["error"] == nil {
		t.Fatal(got)
	}
}
func TestConversationCLI(t *testing.T) {
	f, a, _, id := conversation(t, "hold")
	if r := f.ok("agent", "send", id, "test", "--behavior", "queue", "--no-wait"); r["status"] != "queued" {
		t.Fatal(r)
	}
	if r := f.ok("agent", "stop", id); r["error"] != nil {
		t.Fatal(r)
	}
	if q := queue(t, a, id); q["meta"].(record)["held"] != true || len(q["items"].([]any)) != 1 {
		t.Fatal(q)
	}
}
func TestConversationRecoverySettings(t *testing.T) {
	f, addr := codexFixture(t)
	c, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	features := info["features"].(record)
	if features["resumeOnStartupSetting"] != true || features["idleRuntimeCleanupSetting"] != true {
		t.Fatal("host settings hidden")
	}
	current := rpc(t, c, record{"type": "get_daemon_config_request"}, "get_daemon_config_response")["config"].(record)
	if current["resumeOnStartup"] != false || current["idleRuntimeCleanup"] != true || current["resumePrompt"] != "Resume working." {
		t.Fatal(current)
	}
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"resumePrompt": false}}, "rpc_error")
	changes := record{"resumeOnStartup": true, "idleRuntimeCleanup": false, "resumePrompt": "Continue QA."}
	saved := rpc(t, c, record{"type": "set_daemon_config_request", "config": changes}, "set_daemon_config_response")["config"].(record)
	for key, value := range changes {
		if saved[key] != value {
			t.Fatal(key, saved[key])
		}
	}
	created := toolConversation(t, c, "codex", "hold")
	id := created["agent"].(record)["id"].(string)
	f.ok("restart")
	entries := f.ok("agent", "logs", id)["entries"].([]any)
	if len(entries) < 2 || entries[1].(record)["item"].(record)["text"] != "Continue QA." {
		t.Fatal(entries)
	}
}

func TestConversationStopDuringStartup(t *testing.T) {
	f, _, _, id := conversation(t, "hold")
	f.ok("daemon", "config", "set", "agents.resumeOnStartup", "true")
	f.ok("daemon", "config", "set", "agents.resumePrompt", "delayed")
	f.ok("restart")
	f.ok("agent", "stop", id)
	if s := f.ok("agent", "inspect", id)["agent"].(record); s["status"] != "idle" || s["activeTurn"] != nil {
		t.Fatal(s)
	}
	f.ok("restart")
	if entries := f.ok("agent", "logs", id)["entries"].([]any); len(entries) != 2 {
		t.Fatal(entries)
	}
}

func TestConversationRestart(t *testing.T) {
	f, _, _, id := conversation(t, "hold")
	f.ok("restart")
	if a := f.ok("agent", "inspect", id)["agent"].(record); a["status"] == "running" || a["activeTurn"] != nil {
		t.Fatal(a)
	}
	f.ok("daemon", "config", "set", "agents.resumeOnStartup", "true")
	f.ok("restart")
	if entries := f.ok("agent", "logs", id)["entries"].([]any); len(entries) != 1 {
		t.Fatal(entries)
	}
	f.ok("agent", "send", id, "hold", "--no-wait")
	f.ok("restart")
	if entries := f.ok("agent", "logs", id)["entries"].([]any); len(entries) != 3 || entries[2].(record)["item"].(record)["text"] != "Resume working." {
		t.Fatal(entries)
	}
	f.ok("agent", "stop", id)
	f.ok("restart")
	if entries := f.ok("agent", "logs", id)["entries"].([]any); len(entries) != 3 {
		t.Fatal(entries)
	}
}
func TestConversationArchiveAndSwitch(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	sw := record{"type": "agent.provider.switch.request", "agentId": id, "provider": "codex", "modeId": "read-only", "model": "isolated"}
	if r := rpc(t, a, sw, "agent.provider.switch.response"); r["accepted"] != false {
		t.Fatal(r)
	}
	sw["activeTurnBehavior"] = "interrupt"
	if r := rpc(t, b, sw, "agent.provider.switch.response"); r["accepted"] != true || r["agent"].(record)["currentModeId"] != "read-only" {
		t.Fatal(r)
	}
	if len(f.ok("agent", "logs", id)["entries"].([]any)) != 1 {
		t.Fatal("switch started a turn")
	}
	message(t, a, id, "next", "hold", "steer")
	message(t, b, id, "later", "hold", "queue")
	rpc(t, a, record{"type": "archive_agent_request", "agentId": id}, "agent_archived")
	if r := message(t, b, id, "new", "hold", "steer"); r["accepted"] != false {
		t.Fatal(r)
	}
	if len(f.ok("agent", "ls")["entries"].([]any)) != 0 {
		t.Fatal("archived agent listed")
	}
	history := rpc(t, b, record{"type": "fetch_agent_history_request", "filter": record{"archivedOnly": true}, "search": "HOLD"}, "fetch_agent_history_response")
	if len(history["entries"].([]any)) != 1 {
		t.Fatal(history)
	}
	if r := rpc(t, b, record{"type": "agent.unarchive.request", "agentId": id}, "agent.unarchive.response"); r["error"] != nil {
		t.Fatal(r)
	}
	if q := queue(t, a, id); q["meta"].(record)["held"] != true {
		t.Fatal(q)
	}
	rpc(t, a, record{"type": "delete_agent_request", "agentId": id}, "agent_deleted")
	if r := rpc(t, b, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response"); r["agent"] != nil {
		t.Fatal(r)
	}
}
func TestConversationRewind(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	req := record{"type": "agent.rewind.request", "agentId": id, "messageId": "first", "mode": "conversation"}
	if r := rpc(t, a, req, "agent.rewind.response"); r["ok"] != false {
		t.Fatal(r)
	}
	f.ok("agent", "stop", id)
	if r := rpc(t, b, req, "agent.rewind.response"); r["ok"] != true {
		t.Fatal(r)
	}
	old := rpc(t, a, record{"type": "fetch_agent_timeline_request", "agentId": id, "cursor": record{"epoch": id, "seq": 1}, "direction": "after"}, "fetch_agent_timeline_response")
	if old["reset"] != true || old["epoch"] == id || len(old["entries"].([]any)) != 0 {
		t.Fatal(old)
	}
	if r := rpc(t, b, req, "agent.rewind.response"); r["ok"] != false {
		t.Fatal("rewound twice", r)
	}
	if r := message(t, a, id, "second", "hold", "steer"); r["accepted"] != true {
		t.Fatal(r)
	}
	current := f.ok("agent", "logs", id)
	if len(current["entries"].([]any)) != 1 || current["entries"].([]any)[0].(record)["seqStart"] != float64(3) {
		t.Fatal(current)
	}
}
func TestConversationUnknownRewind(t *testing.T) {
	f, a, b, id := conversation(t, "uncertain")
	f.ok("agent", "stop", id)
	if r := rpc(t, a, record{"type": "agent.rewind.request", "agentId": id, "messageId": "first", "mode": "conversation"}, "agent.rewind.response"); r["ok"] != false {
		t.Fatal(r)
	}
	if r := message(t, b, id, "second", "hold", "steer"); r["accepted"] != false {
		t.Fatal("accepted during unresolved rewind", r)
	}
}
func TestConversationQueueCapacityAndDrain(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	for i := 0; i < 100; i++ {
		if r := message(t, b, id, fmt.Sprint(i), "hold", "queue"); r["deliveryStatus"] != "queued" {
			t.Fatal(i, r)
		}
	}
	if r := message(t, b, id, "overflow", "hold", "queue"); r["accepted"] != false {
		t.Fatal(r)
	}
	if r := message(t, a, id, "release", "complete", "interrupt"); r["accepted"] != true {
		t.Fatal(r)
	}
	var q record
	for i := 0; i < 100; i++ {
		q = queue(t, b, id)
		if len(q["items"].([]any)) == 99 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(q["items"].([]any)) != 99 || q["items"].([]any)[0].(record)["value"].(record)["id"] != "1" {
		t.Fatal("incorrect FIFO order")
	}
	if r := rpc(t, b, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 50}, "wait_for_finish_response"); r["status"] != "timeout" {
		t.Fatal(r)
	}
}
func TestConversationLegacyComplete(t *testing.T) {
	_, a, b, id := conversation(t, "long")
	if r := rpc(t, b, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 15000}, "wait_for_finish_response"); r["status"] != "idle" {
		t.Fatal(r)
	}
	r := rpc(t, a, record{"type": "fetch_agent_timeline_request", "agentId": id, "limit": 0}, "fetch_agent_timeline_response")
	if len(r["entries"].([]any)) != 206 || r["hasOlder"] != false {
		t.Fatal(len(r["entries"].([]any)))
	}
}
func TestConversationForkAndReload(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	rpc(t, a, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response")
	out := rpc(t, b, record{"type": "agent.fork_context.request", "agentId": id}, "agent.fork_context.response")
	s := rpc(t, b, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
	req := record{"type": "agent.create.request", "workspaceId": s["workspaceId"], "idempotencyKey": "fork", "config": record{"provider": "codex", "cwd": s["cwd"]}, "initialPrompt": "hold", "clientMessageId": "forked", "attachments": []any{out["attachment"]}}
	fork := rpc(t, b, req, "agent.create.response")
	if fork["error"] != nil {
		t.Fatal(fork)
	}
	forkID := fork["agent"].(record)["id"]
	rows := rpc(t, a, record{"type": "fetch_agent_timeline_request", "agentId": forkID}, "fetch_agent_timeline_response")["entries"].([]any)
	if fork["agent"].(record)["status"] != "running" || rows[0].(record)["item"].(record)["text"] != "hold" {
		t.Fatal(rows)
	}
	r := rpc(t, a, record{"type": "refresh_agent_request", "agentId": id}, "status")
	if r["status"] != "agent_refreshed" || r["historyDiverged"] != true {
		t.Fatal(r)
	}
	if r := rpc(t, a, record{"type": "agent.config.apply.request", "agentId": id, "config": record{"modeId": "read-only", "modelId": "isolated"}}, "agent.config.apply.response"); r["accepted"] != true {
		t.Fatal(r)
	}
}
func TestConversationInstanceSwitch(t *testing.T) {
	f, _, _, id := conversation(t, "hold")
	f.ok("agent", "stop", id)
	f.ok("daemon", "config", "set", "agents.providers.codex-work", `{"extends":"codex","enabled":true,"label":"Managed work","instanceSettings":{"codexHome":{"mode":"managed"}},"models":[{"id":"isolated","label":"Work model"}]}`)
	f.ok("restart")
	a, _ := invited(t, f.ok("status")["listen"].(string), f.ok("access", "invite", "--add-device", "owner")["token"])
	providers := rpc(t, a, record{"type": "get_providers_snapshot_request"}, "get_providers_snapshot_response")["entries"].([]any)
	// Other installed adapters can follow the Codex family in this snapshot.
	var family []record
	for _, raw := range providers {
		row := raw.(record)
		if row["provider"] == "codex" || row["extends"] == "codex" {
			family = append(family, row)
		}
	}
	if len(family) != 2 || family[0]["provider"] != "codex" || family[1]["provider"] != "codex-work" || family[1]["models"].([]any)[0].(record)["label"] != "Work model" {
		t.Fatal(providers)
	}
	sw := record{"type": "agent.provider.switch.request", "agentId": id, "provider": "codex-work", "modeId": "read-only", "model": "isolated"}
	if r := rpc(t, a, sw, "agent.provider.switch.response"); r["accepted"] != true || r["agent"].(record)["provider"] != "codex-work" {
		t.Fatal(r)
	}
	if rows := f.ok("agent", "logs", id)["entries"].([]any); len(rows) != 2 || rows[1].(record)["item"].(record)["type"] != "provider_switch" {
		t.Fatal(rows)
	}
	if r := message(t, a, id, "followup", "isolated followup", "steer"); r["accepted"] != true {
		t.Fatal(r)
	}
}
func TestConversationHistoryImport(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	s := f.ok("agent", "inspect", id)["agent"].(record)
	req := record{"type": "fetch_recent_provider_sessions_request", "cwd": s["cwd"], "providers": []string{"codex"}}
	recent := rpc(t, a, req, "fetch_recent_provider_sessions_response")
	if len(recent["entries"].([]any)) != 1 {
		t.Fatal(recent)
	}
	source := recent["entries"].([]any)[0].(record)
	if err := os.WriteFile(filepath.Join(filepath.Dir(f.home), "codex-home", "history-cwd"), []byte(s["cwd"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	all := rpc(t, a, record{"type": "fetch_recent_provider_sessions_request", "providers": []string{"codex"}, "limit": 1}, "fetch_recent_provider_sessions_response")
	if rows := all["entries"].([]any); len(rows) != 1 || rows[0].(record)["providerHandleId"] != source["providerHandleId"] {
		t.Fatal("missing second page or unrelated directory shown", all)
	}
	r := record{"type": "import_agent_request", "providerId": "codex", "providerHandleId": source["providerHandleId"], "workspaceId": s["workspaceId"], "cwd": s["cwd"]}
	result := rpc(t, b, r, "status")
	if result["status"] != "agent_resumed" || result["timelineSize"] != float64(2) {
		t.Fatal(result)
	}
	if agent := result["agent"].(record); agent["title"] != "Native Codex title" || agent["model"] != "qa-import" || agent["thinkingOptionId"] != "high" {
		t.Fatal("lost Codex import settings", agent["title"], agent["model"], agent["thinkingOptionId"])
	}
	rows := rpc(t, a, record{"type": "fetch_agent_timeline_request", "agentId": result["agentId"]}, "fetch_agent_timeline_response")["entries"].([]any)
	if len(rows) != 2 || rows[0].(record)["item"].(record)["text"] != "history prompt" || rows[1].(record)["item"].(record)["text"] != "history reply" {
		t.Fatal(rows)
	}
	marker := filepath.Join(filepath.Dir(f.home), "codex-home", "extra-turn")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refresh := record{"type": "refresh_agent_request", "agentId": result["agentId"]}
	for i := 0; i < 2; i++ {
		if got := rpc(t, a, refresh, "status"); got["timelineSize"] != float64(4) || got["historyDiverged"] != false {
			t.Fatal(got)
		}
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if got := rpc(t, a, refresh, "status"); got["timelineSize"] != float64(4) || got["historyDiverged"] != true {
		t.Fatal("shorter history overwrote existing messages", got)
	}
	if r := rpc(t, a, req, "fetch_recent_provider_sessions_response"); len(r["entries"].([]any)) != 0 {
		t.Fatal(r)
	}
	profiles := record{
		"codex-copy": record{"extends": "codex", "label": "Shared", "enabled": true},
		"codex-lab":  record{"extends": "codex", "label": "Lab", "enabled": true, "instanceSettings": record{"codexHome": record{"mode": "managed"}}},
	}
	rpc(t, a, record{"type": "set_daemon_config_request", "config": record{"providers": profiles}}, "set_daemon_config_response")
	req["providers"] = []string{"codex-lab"}
	if list := rpc(t, a, req, "fetch_recent_provider_sessions_response"); len(list["entries"].([]any)) != 1 || list["entries"].([]any)[0].(record)["providerLabel"] != "Lab" {
		t.Fatal("unrelated Codex home lost its thread", list)
	}
	req["providers"] = []string{"codex-copy"}
	if list := rpc(t, a, req, "fetch_recent_provider_sessions_response"); len(list["entries"].([]any)) != 0 || list["filteredAlreadyImportedCount"] != float64(1) {
		t.Fatal("alias listed an owned thread", list)
	}
	r["providerId"] = "codex-copy"
	if duplicate := rpc(t, b, r, "status"); duplicate["status"] != "agent_create_failed" {
		t.Fatal("stale alias selection duplicated a session", duplicate)
	}
	rpc(t, a, record{"type": "archive_agent_request", "agentId": result["agentId"]}, "agent_archived")
	req["providers"] = []string{"codex"}
	if recent := rpc(t, a, req, "fetch_recent_provider_sessions_response"); len(recent["entries"].([]any)) != 1 {
		t.Fatal("archived foreground thread must be available for restoration", recent)
	}
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r["providerId"] = "codex"
	delete(r, "workspaceId")
	r["newWorkspace"] = true
	restored := rpc(t, b, r, "status")
	if restored["agentId"] != result["agentId"] || restored["timelineSize"] != float64(4) {
		t.Fatal("restore duplicated or replaced existing history", restored)
	}
	saved := rpc(t, a, record{"type": "fetch_agent_request", "agentId": result["agentId"]}, "fetch_agent_response")["agent"].(record)
	if saved["archivedAt"] != nil || saved["workspaceId"] == s["workspaceId"] || saved["status"] != "idle" {
		t.Fatal("restore ignored destination", saved)
	}
}
func TestConversationBackground(t *testing.T) {
	_, a, b, id := conversation(t, "background")
	list := func() []any {
		return rpc(t, a, record{"type": "agent.background_work.list.request", "agentId": id}, "agent.background_work.list.response")["items"].([]any)
	}
	var items []any
	for i := 0; i < 100; i++ {
		items = list()
		if len(items) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(items) != 1 {
		t.Fatal(items)
	}
	item := items[0].(record)
	req := record{"type": "agent.background_work.stop.request", "agentId": id, "itemId": item["id"], "stopToken": "expired"}
	if r := rpc(t, b, req, "agent.background_work.stop.response"); r["error"] == nil {
		t.Fatal(r)
	}
	req["stopToken"] = item["stopToken"]
	if r := rpc(t, b, req, "agent.background_work.stop.response"); r["error"] != nil {
		t.Fatal(r)
	}
	if len(list()) != 0 {
		t.Fatal("background still active")
	}
}
func TestConversationWithdrawalDuringDispatch(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	if r := message(t, a, id, "slow", "delayed", "queue"); r["deliveryStatus"] != "queued" {
		t.Fatal(r)
	}
	send(t, a, record{"type": "session", "message": record{"type": "agent.queue.promote.request", "requestId": "start", "agentId": id, "messageId": "slow", "activeTurnBehavior": "interrupt"}})
	for i := 0; i < 100; i++ {
		q := queue(t, b, id)["items"].([]any)
		if len(q) > 0 && q[0].(record)["value"].(record)["state"] == "dispatching" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	r := rpc(t, b, record{"type": "agent.queue.withdraw.request", "agentId": id, "messageId": "slow"}, "agent.queue.withdraw.response")
	if r["withdrawn"] != false || r["reason"] != "already_dispatching" || r["item"] != nil {
		t.Fatal(r)
	}
	if r := receive(t, a)["message"].(record)["payload"].(record); r["promoted"] != true {
		t.Fatal(r)
	}
}
func TestConversationBeforeWithoutCursor(t *testing.T) {
	_, _, c, id := conversation(t, "complete")
	waitAgentTool(t, c, id, "idle")
	for _, projection := range []string{"projected", "canonical"} {
		req := record{"type": "fetch_agent_timeline_request", "agentId": id, "projection": projection, "direction": "before", "limit": 1}
		page := rpc(t, c, req, "fetch_agent_timeline_response")
		if len(page["entries"].([]any)) != 1 || page["hasNewer"] != false {
			t.Fatal("missing latest entry", projection)
		}
		req["cursor"] = record{"epoch": page["epoch"], "seq": 0}
		first := rpc(t, c, req, "fetch_agent_timeline_response")
		if len(first["entries"].([]any)) != 0 || first["hasNewer"] != true {
			t.Fatal("wrong boundary", projection)
		}
	}
}
func TestConversationTurnBoundaries(t *testing.T) {
	f, a, b, id := conversation(t, "wait for approval")
	_, info := invited(t, f.ok("status")["listen"].(string), f.ok("access", "invite", "--add-device", "owner")["token"])
	if info["features"].(record)["wholeTurnTimeline"] != true {
		t.Fatal("SDK drops wholeTurns without server support")
	}
	for i := 0; i < 100; i++ {
		snapshot := rpc(t, a, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response")["agent"].(record)
		if len(snapshot["pendingPermissions"].([]any)) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	send(t, a, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": "permission-cmd", "response": record{"behavior": "deny"}}})
	if received := receive(t, a)["message"].(record); received["type"] != "agent_permission_resolved" {
		t.Fatal(received)
	}
	rpc(t, b, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 5000}, "wait_for_finish_response")
	r := rpc(t, b, record{"type": "fetch_agent_timeline_request", "agentId": id, "wholeTurns": true, "limit": 1}, "fetch_agent_timeline_response")
	entries := r["entries"].([]any)
	if len(entries) != 2 || entries[0].(record)["turnId"] != "turn" || entries[1].(record)["turnId"] != "turn" {
		t.Fatal(entries)
	}
	jump := rpc(t, b, record{"type": "fetch_agent_timeline_request", "agentId": id, "direction": "before", "cursor": record{"epoch": r["epoch"], "seq": 2}, "limit": 1, "wholeTurns": true, "mergeWindow": true}, "fetch_agent_timeline_response")
	if len(jump["entries"].([]any)) != 2 {
		t.Fatal("jump omitted the reply", jump["entries"])
	}

}
func TestConversationBulkClose(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	message(t, b, id, "later", "hold", "queue")
	got := rpc(t, a, record{"type": "close_items_request", "agentIds": []string{id, "missing"}}, "close_items_response")
	if len(got["agents"].([]any)) != 1 || len(got["failedAgents"].([]any)) != 1 {
		t.Fatal(got)
	}
	if r := rpc(t, b, record{"type": "fetch_agent_request", "agentId": id}, "fetch_agent_response"); r["agent"].(record)["archivedAt"] == nil {
		t.Fatal(r)
	}
	if q := queue(t, b, id); q["meta"].(record)["held"] != true {
		t.Fatal(q)
	}
}
func TestConversationModernPaging(t *testing.T) {
	f, a, _, id := conversation(t, "long")
	if r := rpc(t, a, record{"type": "wait_for_finish_request", "agentId": id, "timeoutMs": 20000}, "wait_for_finish_response"); r["status"] != "idle" {
		t.Fatal(r)
	}
	_, key, _ := ed25519.GenerateKey(nil)
	b := socket(t, f.ok("status")["listen"].(string), "")
	h := hello()
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	h["capabilities"].(record)["bounded_timeline_pages"] = true
	h["capabilities"].(record)["timeline_rewind_operations"] = true
	info(t, sendProof(t, b, h, key, false))
	req := record{"type": "fetch_agent_timeline_request", "agentId": id, "direction": "after", "cursor": record{"epoch": id, "seq": 0}, "limit": 0}
	page := rpc(t, b, req, "fetch_agent_timeline_response")
	if len(page["entries"].([]any)) != 200 || page["hasNewer"] != true {
		t.Fatal("bounded page lost its continuation")
	}
	req["cursor"] = page["endCursor"]
	last := rpc(t, b, req, "fetch_agent_timeline_response")
	if len(last["entries"].([]any)) != 6 || last["hasNewer"] != false {
		t.Fatal("bad final page")
	}
	req["cursor"] = record{"epoch": "prior", "seq": 1}
	reset := rpc(t, b, req, "fetch_agent_timeline_response")
	if reset["reset"] != true || reset["direction"] != "tail" || reset["hasOlder"] != true {
		t.Fatal("foreign epoch did not reset")
	}
}
func TestConversationHandoff(t *testing.T) {
	_, a, b, id := conversation(t, "hold")
	if r := message(t, a, id, "next", "hold", "queue"); r["deliveryStatus"] != "queued" {
		t.Fatal(r)
	}
	rpc(t, b, record{"type": "agent.timeline.set_subscription.request", "agentIds": []string{id}}, "agent.timeline.set_subscription.response")
	message(t, a, id, "regular", "complete", "interrupt")
	for {
		ev := receive(t, b)["message"].(record)["payload"].(record)["event"].(record)
		if ev["type"] == "turn_completed" {
			if ev["nextTurnPending"] != true {
				t.Fatal(ev)
			}
			break
		}
	}
}
func TestConversationWorkspaceArchive(t *testing.T) {
	f, a, b, id := conversation(t, "hold")
	workspace := f.ok("agent", "inspect", id)["agent"].(record)["workspaceId"]
	message(t, b, id, "later", "hold", "queue")
	r := rpc(t, a, record{"type": "archive_workspace_request", "workspaceId": workspace, "force": true}, "archive_workspace_response")
	if r["error"] != nil {
		t.Fatal(r)
	}
	if r := message(t, b, id, "after", "hold", "queue"); r["accepted"] != false {
		t.Fatal(r)
	}
	if r := rpc(t, a, record{"type": "workspace.archive.undo.request", "workspaceId": workspace}, "workspace.archive.undo.response"); r["error"] != nil {
		t.Fatal(r)
	}
	if q := queue(t, b, id); q["meta"].(record)["held"] != true {
		t.Fatal(q)
	}
	if s := f.ok("agent", "inspect", id)["agent"].(record); s["status"] == "running" || s["activeTurn"] != nil {
		t.Fatal(s)
	}
}

func TestSendWaitsForBackground(t *testing.T) {
	f, c, _, id := conversation(t, "complete")
	waitAgentTool(t, c, id, "idle")
	if got := f.ok("agent", "send", id, "complete"); got["status"] != "completed" {
		t.Fatal(got)
	}
	if got := f.ok("agent", "send", id, "background", "--timeout", "1"); got["status"] != "timeout" {
		t.Fatal(got)
	}
	items := rpc(t, c, record{"type": "agent.background_work.list.request", "agentId": id}, "agent.background_work.list.response")["items"].([]any)
	if len(items) != 1 {
		t.Fatal("expected a single live task after timeout")
	}
	work := items[0].(record)
	if r := rpc(t, c, record{"type": "agent.background_work.stop.request", "agentId": id, "itemId": work["id"], "stopToken": work["stopToken"]}, "agent.background_work.stop.response"); r["error"] != nil {
		t.Fatal(r)
	}
	waitAgentTool(t, c, id, "idle")
	if got := f.ok("agent", "send", id, "wait for approval"); got["status"] != "permission" {
		t.Fatal(got)
	}
}

func TestSendWaitsForQueueUnlessNoWait(t *testing.T) {
	f, _, _, id := conversation(t, "hold")
	if r := f.ok("agent", "send", id, "queued", "--behavior", "queue", "--timeout", "1"); r["status"] != "timeout" {
		t.Fatal(r)
	}
	f.ok("agent", "stop", id)
}
